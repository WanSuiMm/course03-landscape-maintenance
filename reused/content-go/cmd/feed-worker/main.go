package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"searchforge.local/content-go/internal/feed"
	"searchforge.local/content-go/internal/platform"
)

const (
	shutdownTimeout = 9 * time.Second
	closeTimeout    = 2 * time.Second
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	dsn := strings.TrimSpace(os.Getenv("SF_GO_DATABASE_URL"))
	if dsn == "" {
		return errors.New("SF_GO_DATABASE_URL is required")
	}
	schema := strings.TrimSpace(os.Getenv("SF_GO_SCHEMA"))
	if schema == "" {
		schema = "sf_go_v1"
	}
	if !validSchema(schema) {
		return errors.New("SF_GO_SCHEMA must be a lowercase PostgreSQL identifier of at most 63 characters")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	repo, err := openRepository(ctx, dsn, schema, cfg)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return errors.New("feed worker could not connect to the database after bounded retries")
	}
	defer closeRepository(repo, closeTimeout)

	worker, err := feed.New(repo, cfg)
	if err != nil {
		return errors.New("feed worker configuration is invalid")
	}

	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	select {
	case runErr := <-done:
		return finish(worker, ctx, runErr)
	case <-ctx.Done():
		timer := time.NewTimer(shutdownTimeout)
		defer timer.Stop()
		select {
		case runErr := <-done:
			return finish(worker, ctx, runErr)
		case <-timer.C:
			return errors.New("feed worker shutdown deadline exceeded")
		}
	}
}

func loadConfig() (feed.WorkerConfig, error) {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown-host"
	}
	cfg := feed.DefaultWorkerConfig(fmt.Sprintf("%s-%d", host, os.Getpid()))
	if cfg.Workers, err = intEnv("SF_GO_FEED_WORKERS", cfg.Workers); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.BatchSize, err = intEnv("SF_GO_FEED_BATCH_SIZE", cfg.BatchSize); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.MaxAttempts, err = intEnv("SF_GO_FEED_MAX_ATTEMPTS", cfg.MaxAttempts); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.MaxConsecutivePollErrors, err = intEnv("SF_GO_FEED_MAX_POLL_ERRORS", cfg.MaxConsecutivePollErrors); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.LeaseDuration, err = secondsEnv("SF_GO_FEED_LEASE_SECONDS", cfg.LeaseDuration); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.BatchTimeout, err = secondsEnv("SF_GO_FEED_BATCH_TIMEOUT_SECONDS", cfg.BatchTimeout); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.PollInterval, err = secondsEnv("SF_GO_FEED_POLL_INTERVAL_SECONDS", cfg.PollInterval); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.RetryBackoffBase, err = secondsEnv("SF_GO_FEED_RETRY_BACKOFF_BASE_SECONDS", cfg.RetryBackoffBase); err != nil {
		return feed.WorkerConfig{}, err
	}
	if cfg.RetryBackoffCap, err = secondsEnv("SF_GO_FEED_RETRY_BACKOFF_CAP_SECONDS", cfg.RetryBackoffCap); err != nil {
		return feed.WorkerConfig{}, err
	}
	if err := cfg.Validate(); err != nil {
		return feed.WorkerConfig{}, errors.New("feed worker configuration is invalid")
	}
	return cfg, nil
}

func intEnv(name string, fallback int) (int, error) {
	value, ok := os.LookupEnv(name)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return parsed, nil
}

func secondsEnv(name string, fallback time.Duration) (time.Duration, error) {
	value, ok := os.LookupEnv(name)
	if !ok {
		return fallback, nil
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || seconds > int64((time.Duration(1<<63-1))/time.Second) || seconds < int64((time.Duration(-1<<63))/time.Second) {
		return 0, fmt.Errorf("%s must be a valid number of seconds", name)
	}
	return time.Duration(seconds) * time.Second, nil
}

func openRepository(ctx context.Context, dsn, schema string, cfg feed.WorkerConfig) (*platform.Store, error) {
	for attempt := 1; attempt <= cfg.MaxConsecutivePollErrors; attempt++ {
		startupTimeout := cfg.BatchTimeout
		if startupTimeout > 5*time.Second {
			startupTimeout = 5 * time.Second
		}
		startupCtx, cancel := context.WithTimeout(ctx, startupTimeout)
		repo, err := platform.Open(startupCtx, dsn, schema)
		if err == nil {
			err = repo.Ping(startupCtx)
		}
		cancel()
		if err == nil {
			return repo, nil
		}
		if ctx.Err() != nil {
			closeRepository(repo, closeTimeout)
			return nil, ctx.Err()
		}
		closeRepository(repo, closeTimeout)
		if attempt == cfg.MaxConsecutivePollErrors {
			break
		}
		delay := openBackoff(cfg, attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, errors.New("database unavailable")
}

func finish(worker *feed.Worker, ctx context.Context, runErr error) error {
	if runErr != nil {
		return runErr
	}
	if ctx.Err() != nil {
		if err := json.NewEncoder(os.Stdout).Encode(worker.Snapshot()); err != nil {
			return errors.New("feed worker could not write its shutdown snapshot")
		}
	}
	return nil
}

func closeRepository(repo *platform.Store, timeout time.Duration) {
	if repo == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = repo.Close()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func openBackoff(cfg feed.WorkerConfig, attempt int) time.Duration {
	delay := cfg.RetryBackoffBase
	for i := 1; i < attempt && delay < cfg.RetryBackoffCap; i++ {
		if delay > cfg.RetryBackoffCap/2 {
			return cfg.RetryBackoffCap
		}
		delay *= 2
	}
	if delay > cfg.RetryBackoffCap {
		return cfg.RetryBackoffCap
	}
	return delay
}

func validSchema(schema string) bool {
	if len(schema) < 1 || len(schema) > 63 || schema[0] < 'a' || schema[0] > 'z' {
		return false
	}
	for _, character := range schema[1:] {
		if !(character >= 'a' && character <= 'z') && !(character >= '0' && character <= '9') && character != '_' {
			return false
		}
	}
	return true
}
