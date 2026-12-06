package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	workspace "creatordesk.local/workspace"
	api "creatordesk.local/workspace/api"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	address := os.Getenv("P3_WORKSPACE_LISTEN")
	if address == "" {
		address = "127.0.0.1:8743"
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("P3_WORKSPACE_LISTEN must use a numeric loopback address; use a tunnel for remote access")
	}
	passwordAddress, passwordMode := os.LookupEnv("P3_PASSWORD_AUTH_LISTEN")
	var interceptor grpc.UnaryServerInterceptor
	if !passwordMode {
		legacy, err := workspaceAuthFromEnv()
		if err != nil {
			return err
		}
		interceptor = legacy
	}
	dsn := os.Getenv("P3_DATABASE_URL")
	if dsn == "" {
		return errors.New("P3_DATABASE_URL is required")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return errors.New("invalid P3_DATABASE_URL")
	}
	config.MaxConns = 8
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(probe, config)
	if err != nil {
		return errors.New("cannot open P3 PostgreSQL pool")
	}
	defer pool.Close()
	if err := pool.Ping(probe); err != nil {
		return errors.New("cannot reach P3 PostgreSQL")
	}
	landscape := workspace.NewLandscape(pool)
	if err := landscape.CheckSchema(probe); err != nil {
		return errors.New("course 03 schema unavailable; apply migrations and configure database privileges")
	}
	var httpServer *http.Server
	var httpListener net.Listener
	if passwordMode {
		login, err := newPasswordAuth(probe, pool)
		if err != nil {
			return err
		}
		httpListener, err = passwordAuthListener(passwordAddress)
		if err != nil {
			return err
		}
		defer httpListener.Close()
		httpServer = &http.Server{Handler: login, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second,
			WriteTimeout: 8 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8 << 10}
		defer httpServer.Close()
		interceptor = login.intercept
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", address, err)
	}
	defer listener.Close()
	server := grpc.NewServer(grpc.MaxRecvMsgSize(32<<10), grpc.MaxSendMsgSize(2<<20), grpc.UnaryInterceptor(interceptor))
	defer server.Stop()
	api.RegisterWorkspaceServiceServer(server, workspace.NewController(landscape))
	done := make(chan error, 2)
	go func() { done <- server.Serve(listener) }()
	if httpServer != nil {
		go func() { done <- httpServer.Serve(httpListener) }()
		log.Printf("P3 password login listening on %s", httpListener.Addr())
	}
	log.Printf("P3 workspace controller listening on %s", listener.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if httpServer != nil {
			_ = httpServer.Close()
		}
		timer := time.AfterFunc(5*time.Second, server.Stop)
		defer timer.Stop()
		server.GracefulStop()
		return nil
	}
}

func workspaceAuthFromEnv() (grpc.UnaryServerInterceptor, error) {
	roleEnv := []string{"P3_VIEWER_TOKEN", "P3_DISPATCHER_TOKEN", "P3_REVIEWER_TOKEN", "P3_REVIEWER_ID"}
	roleMode := false
	for _, name := range roleEnv {
		if _, ok := os.LookupEnv(name); ok {
			roleMode = true
		}
	}
	if roleMode {
		return roleAuth(
			os.Getenv("P3_VIEWER_TOKEN"), os.Getenv("P3_DISPATCHER_TOKEN"),
			os.Getenv("P3_REVIEWER_TOKEN"), os.Getenv("P3_REVIEWER_ID"),
		)
	}
	token := os.Getenv("P3_WORKSPACE_TOKEN")
	if len(token) < 24 || strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("P3_WORKSPACE_TOKEN must be at least 24 bytes and contain no whitespace")
	}
	return auth(token), nil
}

type workspaceRole uint8

const (
	roleViewer workspaceRole = iota + 1
	roleDispatcher
	roleReviewer
)

func roleAuth(viewerToken, dispatcherToken, reviewerToken, reviewerID string) (grpc.UnaryServerInterceptor, error) {
	tokens := [...]string{viewerToken, dispatcherToken, reviewerToken}
	for _, token := range tokens {
		if len(token) < 32 || strings.IndexFunc(token, unicode.IsSpace) >= 0 {
			return nil, errors.New("role tokens must each be at least 32 bytes and contain no whitespace")
		}
	}
	if tokens[0] == tokens[1] || tokens[0] == tokens[2] || tokens[1] == tokens[2] {
		return nil, errors.New("role tokens must be unique")
	}
	reviewerNumber, err := strconv.ParseInt(reviewerID, 10, 64)
	if err != nil || reviewerNumber <= 0 || strconv.FormatInt(reviewerNumber, 10) != reviewerID {
		return nil, errors.New("P3_REVIEWER_ID must be a canonical positive database ID")
	}
	expected := [3][sha256.Size]byte{
		sha256.Sum256([]byte("Bearer " + viewerToken)),
		sha256.Sum256([]byte("Bearer " + dispatcherToken)),
		sha256.Sum256([]byte("Bearer " + reviewerToken)),
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		values := metadata.ValueFromIncomingContext(ctx, "authorization")
		if len(values) != 1 {
			return nil, status.Error(codes.Unauthenticated, "workspace authorization required")
		}
		actual := sha256.Sum256([]byte(values[0]))
		var selected workspaceRole
		for i := range expected {
			if subtle.ConstantTimeCompare(actual[:], expected[i][:]) == 1 {
				selected = workspaceRole(i + 1)
			}
		}
		if selected == 0 {
			return nil, status.Error(codes.Unauthenticated, "workspace authorization required")
		}
		if !roleAllows(selected, info.FullMethod) {
			return nil, status.Error(codes.PermissionDenied, "workspace role cannot call this method")
		}
		if selected == roleReviewer && info.FullMethod == api.WorkspaceService_Review_FullMethodName {
			review, ok := req.(*api.ReviewRequest)
			if !ok {
				return nil, status.Error(codes.Internal, "invalid review request")
			}
			requestedID := strings.TrimSpace(review.GetReviewerId())
			if requestedID != "" && requestedID != reviewerID {
				return nil, status.Error(codes.PermissionDenied, "reviewer identity does not match credential")
			}
			review.ReviewerId = reviewerID
		}
		call, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		return next(call, req)
	}, nil
}

func roleAllows(role workspaceRole, method string) bool {
	switch method {
	case api.WorkspaceService_Describe_FullMethodName, api.WorkspaceService_List_FullMethodName:
		return role == roleViewer || role == roleDispatcher || role == roleReviewer
	case api.WorkspaceService_Create_FullMethodName,
		api.WorkspaceService_Transition_FullMethodName,
		api.WorkspaceService_Rework_FullMethodName:
		return role == roleDispatcher
	case api.WorkspaceService_Review_FullMethodName:
		return role == roleReviewer
	default:
		return false
	}
}

func auth(token string) grpc.UnaryServerInterceptor {
	expected := sha256.Sum256([]byte("Bearer " + token))
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		values := metadata.ValueFromIncomingContext(ctx, "authorization")
		if len(values) != 1 {
			return nil, status.Error(codes.Unauthenticated, "workspace authorization required")
		}
		actual := sha256.Sum256([]byte(values[0]))
		if subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			return nil, status.Error(codes.Unauthenticated, "workspace authorization required")
		}
		call, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		return next(call, req)
	}
}
