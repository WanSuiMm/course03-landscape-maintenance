package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"searchforge.local/content-go/internal/config"
	"searchforge.local/content-go/internal/httpapi"
	"searchforge.local/content-go/internal/platform"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	migrate := flag.Bool("migrate", false, "apply the isolated Go schema before serving")
	webRoot := flag.String("web-root", "", "serve the built community web directory on the API origin")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected command-line argument")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	openCtx, cancelOpen := context.WithTimeout(context.Background(), cfg.DBConnectTimeout)
	store, err := platform.Open(openCtx, cfg.DatabaseURL, cfg.Schema)
	cancelOpen()
	if err != nil {
		return errors.New("database initialization failed")
	}
	defer func() { _ = store.Close() }()

	if *migrate {
		migrationCtx, cancelMigration := context.WithTimeout(context.Background(), 2*time.Minute)
		err := store.Migrate(migrationCtx)
		cancelMigration()
		if err != nil {
			return errors.New("database migration failed")
		}
	}
	pingCtx, cancelPing := context.WithTimeout(context.Background(), cfg.DBConnectTimeout)
	err = store.Ping(pingCtx)
	cancelPing()
	if err != nil {
		return errors.New("database is not ready; apply the Go schema migration before serving")
	}

	handler := httpapi.NewServer(store, httpapi.Config{
		RequestTimeout:     cfg.RequestTimeout,
		MaxConcurrent:      cfg.MaxConcurrent,
		ProjectionToken:    cfg.ProjectionToken,
		ProjectionConsumer: cfg.ProjectionConsumer,
		AuthBurst:          cfg.AuthBurst,
		AuthRatePerSecond:  cfg.AuthRatePerSecond,
	})
	if *webRoot != "" {
		handler, err = serveCommunityWeb(handler, *webRoot)
		if err != nil {
			return err
		}
	}
	requestIOTimeout := cfg.RequestTimeout + 5*time.Second
	server := &http.Server{
		Addr:              cfg.Address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       requestIOTimeout,
		WriteTimeout:      requestIOTimeout,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}

	shutdownSignal, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- server.ListenAndServe() }()

	select {
	case <-shutdownSignal.Done():
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancelShutdown()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return errors.New("HTTP server shutdown did not complete")
		}
		return nil
	case serveErr := <-serveErrors:
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}
		return errors.New("HTTP server failed to start or stopped unexpectedly")
	}
}

var _ platform.APIRepository = (*platform.Store)(nil)
