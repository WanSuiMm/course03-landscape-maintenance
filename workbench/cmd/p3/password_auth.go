package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	workspace "creatordesk.local/workspace"
	api "creatordesk.local/workspace/api"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var courseUsername = regexp.MustCompile(`^[a-z0-9_][a-z0-9_.-]{2,63}$`)

type passwordAuth struct {
	pool      *pgxpool.Pool
	dummyHash []byte
	slots     chan struct{}
}

func newPasswordAuth(ctx context.Context, pool *pgxpool.Pool) (*passwordAuth, error) {
	var ready bool
	err := pool.QueryRow(ctx, `SELECT
		to_regclass('course03_greening.workspace_accounts') IS NOT NULL
		AND to_regclass('course03_greening.workspace_sessions') IS NOT NULL
		AND to_regclass('course03_greening.work_order_audit') IS NOT NULL
		AND EXISTS (SELECT 1 FROM pg_catalog.pg_trigger
			WHERE tgrelid='course03_greening.work_orders'::regclass
			AND tgname='trg_course03_work_order_audit' AND tgenabled IN ('O', 'A'))`).Scan(&ready)
	if err != nil || !ready {
		return nil, errors.New("password mode requires both authentication and audit migrations")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("course-dummy-non-account"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	return &passwordAuth{pool: pool, dummyHash: hash, slots: make(chan struct{}, 4)}, nil
}

func (a *passwordAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path != "/login" && r.URL.Path != "/logout" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if r.URL.Path == "/logout" {
		token := tokenFromHeader(r.Header.Get("Authorization"))
		if token == "" || r.ContentLength != 0 {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		hash := sha256.Sum256([]byte(token))
		if _, err := a.pool.Exec(ctx, `DELETE FROM course03_greening.workspace_sessions WHERE token_hash=$1`, hash[:]); err != nil {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	var input struct {
		Username string
		Password string
	}
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	reader.DisallowUnknownFields()
	if err := reader.Decode(&input); err != nil || reader.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	username := strings.ToLower(strings.TrimSpace(input.Username))
	if !courseUsername.MatchString(username) || len(input.Password) == 0 || len(input.Password) > 72 || strings.ContainsAny(input.Password, "\x00\r\n") {
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		http.Error(w, "temporarily busy", http.StatusTooManyRequests)
		return
	}
	token, role, err := a.login(ctx, username, input.Password)
	if err != nil {
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if token == "" {
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{"token": token, "role": role})
}

func (a *passwordAuth) login(ctx context.Context, username, password string) (string, string, error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(context.Background())
	var id int64
	var hash, role string
	var active, locked bool
	err = tx.QueryRow(ctx, `SELECT id,password_hash,role,is_active,coalesce(locked_until>clock_timestamp(),false)
		FROM course03_greening.workspace_accounts WHERE username=$1 FOR UPDATE`, username).
		Scan(&id, &hash, &role, &active, &locked)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (!active || locked) {
		_ = bcrypt.CompareHashAndPassword(a.dummyHash, []byte(password))
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		_, err = tx.Exec(ctx, `UPDATE course03_greening.workspace_accounts
		SET failed_attempts=CASE WHEN locked_until IS NOT NULL THEN 1 ELSE least(failed_attempts+1,5) END,
		    locked_until=CASE WHEN locked_until IS NULL AND failed_attempts>=4 THEN clock_timestamp()+interval '15 minutes' ELSE NULL END
		WHERE id=$1`, id)
		if err != nil {
			return "", "", err
		}
		return "", "", tx.Commit(ctx)
	}
	_, err = tx.Exec(ctx, `UPDATE course03_greening.workspace_accounts SET failed_attempts=0, locked_until=NULL WHERE id=$1`, id)
	if err != nil {
		return "", "", err
	}
	random := make([]byte, 32)
	if _, err = rand.Read(random); err != nil {
		return "", "", err
	}
	token := base64.RawURLEncoding.EncodeToString(random)
	digest := sha256.Sum256([]byte(token))
	_, err = tx.Exec(ctx, `INSERT INTO course03_greening.workspace_sessions(token_hash,account_id) VALUES($1,$2)`, digest[:], id)
	if err != nil {
		return "", "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", err
	}
	return token, role, nil
}

func tokenFromHeader(value string) string {
	scheme, token, found := strings.Cut(value, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || len(token) != 43 {
		return ""
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(token); err != nil {
		return ""
	}
	return token
}

func (a *passwordAuth) intercept(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	headers := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(headers) != 1 || tokenFromHeader(headers[0]) == "" {
		return nil, status.Error(codes.Unauthenticated, "course session required")
	}
	token := tokenFromHeader(headers[0])
	digest := sha256.Sum256([]byte(token))
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var actor int64
	var name, reviewerID string
	err := a.pool.QueryRow(call, `UPDATE course03_greening.workspace_sessions s SET last_seen_at=clock_timestamp()
		FROM course03_greening.workspace_accounts a
		WHERE s.account_id=a.id AND a.is_active AND s.token_hash=$1
		AND s.last_seen_at>clock_timestamp()-interval '30 minutes'
		RETURNING a.id,a.role,coalesce(a.reviewer_id::text,'')`, digest[:]).Scan(&actor, &name, &reviewerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Error(codes.Unauthenticated, "course session expired")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "course session service unavailable")
	}
	role := map[string]workspaceRole{"viewer": roleViewer, "dispatcher": roleDispatcher, "reviewer": roleReviewer}[name]
	if !roleAllows(role, info.FullMethod) {
		return nil, status.Error(codes.PermissionDenied, "course role cannot call method")
	}
	if info.FullMethod == api.WorkspaceService_Review_FullMethodName {
		review := req.(*api.ReviewRequest)
		if incoming := strings.TrimSpace(review.GetReviewerId()); incoming != "" && incoming != reviewerID {
			return nil, status.Error(codes.PermissionDenied, "reviewer must match signed-in account")
		}
		review.ReviewerId = reviewerID
	}
	answer, err := next(workspace.WithAuditActor(call, actor), req)
	if err != nil {
		return nil, err
	}
	if description, ok := answer.(*api.DescribeResponse); ok {
		for _, resource := range description.Resources {
			resource.CanCreate = resource.CanCreate && role == roleDispatcher
			resource.CanTransition = resource.CanTransition && role == roleDispatcher
			resource.CanRework = resource.CanRework && role == roleDispatcher
			resource.CanReview = resource.CanReview && role == roleReviewer
		}
	}
	if list, ok := req.(*api.ListRequest); ok && role == roleReviewer && list.Resource == "reviewers" {
		if result, ok := answer.(*api.ListResponse); ok {
			for _, record := range result.Records {
				if record.GetId() == reviewerID {
					return &api.ListResponse{Records: []*api.Record{record}}, nil
				}
			}
			return &api.ListResponse{}, nil
		}
	}
	return answer, nil
}

func passwordAuthListener(address string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() || portErr != nil || number < 1 || number > 65535 {
		return nil, errors.New("P3_PASSWORD_AUTH_LISTEN must use a numeric loopback address and explicit port")
	}
	return net.Listen("tcp", address)
}
