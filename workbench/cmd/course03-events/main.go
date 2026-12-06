package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	databaseURLEnv = "COURSE03_EVENTS_DATABASE_URL"
	batchSize      = 100
	pollInterval   = time.Second
)

const relayReadySQL = `
SELECT pg_catalog.has_schema_privilege(current_user, 'course03_greening', 'USAGE')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_outbox', 'SELECT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_outbox', 'relayed_at', 'UPDATE')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_ledger', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_ledger', 'outbox_event_id', 'SELECT')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_relay_receipts', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_relay_receipts', 'outbox_event_id', 'SELECT')`

const analyticsReadySQL = `
SELECT pg_catalog.has_schema_privilege(current_user, 'course03_greening', 'USAGE')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_ledger', 'SELECT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_ledger', 'projected_at', 'UPDATE')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_analytics_applied', 'SELECT')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_analytics_applied', 'INSERT')
	AND pg_catalog.has_table_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'SELECT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'event_day', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'event_type', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'from_status', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'to_status', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'event_count', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'first_occurred_at', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'last_occurred_at', 'INSERT')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'event_count', 'UPDATE')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'first_occurred_at', 'UPDATE')
	AND pg_catalog.has_column_privilege(current_user, 'course03_greening.work_order_event_analytics_counts', 'last_occurred_at', 'UPDATE')`

type workerMode string

const (
	relayMode     workerMode = "relay"
	analyticsMode workerMode = "analytics"
)

type options struct {
	mode workerMode
	once bool
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "course03-events:", err)
		os.Exit(1)
	}
}

func parseArgs(args []string) (options, error) {
	if len(args) == 0 {
		return options{}, errors.New("usage: course03-events relay|analytics [--once]")
	}
	mode := workerMode(args[0])
	if mode != relayMode && mode != analyticsMode {
		return options{}, errors.New("worker must be relay or analytics")
	}
	flags := flag.NewFlagSet("course03-events "+string(mode), flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	once := flags.Bool("once", false, "process one bounded batch and exit")
	if err := flags.Parse(args[1:]); err != nil {
		return options{}, errors.New("invalid worker flags")
	}
	if flags.NArg() != 0 {
		return options{}, errors.New("unexpected positional argument")
	}
	return options{mode: mode, once: *once}, nil
}

func run(args []string) error {
	opt, err := parseArgs(args)
	if err != nil {
		return err
	}
	dsn := os.Getenv(databaseURLEnv)
	if dsn == "" {
		return errors.New("COURSE03_EVENTS_DATABASE_URL is required")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return errors.New("COURSE03_EVENTS_DATABASE_URL is invalid")
	}
	config.MaxConns = 4
	config.ConnConfig.RuntimeParams["application_name"] = "course03-events-" + string(opt.mode)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probeCtx, cancelProbe := context.WithTimeout(ctx, 5*time.Second)
	defer cancelProbe()
	pool, err := pgxpool.NewWithConfig(probeCtx, config)
	if err != nil {
		return errors.New("cannot open PostgreSQL pool")
	}
	defer pool.Close()
	if err := pool.Ping(probeCtx); err != nil {
		return errors.New("cannot reach PostgreSQL")
	}
	if err := checkWorkerPrivileges(probeCtx, pool, opt.mode); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(os.Stdout, "course03-events ready worker=%s batch_size=%d once=%t\n", opt.mode, batchSize, opt.once); err != nil {
		return errors.New("cannot write readiness line")
	}

	processor := relayBatch
	if opt.mode == analyticsMode {
		processor = analyticsBatch
	}
	for {
		batchCtx, cancelBatch := context.WithTimeout(ctx, 15*time.Second)
		processed, err := processor(batchCtx, pool)
		cancelBatch()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("%s batch failed", opt.mode)
		}
		if opt.once {
			_, _ = fmt.Fprintf(os.Stdout, "course03-events batch worker=%s processed=%d\n", opt.mode, processed)
			return nil
		}
		if processed > 0 {
			_, _ = fmt.Fprintf(os.Stdout, "course03-events batch worker=%s processed=%d\n", opt.mode, processed)
			continue
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func checkWorkerPrivileges(ctx context.Context, pool *pgxpool.Pool, mode workerMode) error {
	query := relayReadySQL
	if mode == analyticsMode {
		query = analyticsReadySQL
	}
	var ready bool
	if err := pool.QueryRow(ctx, query).Scan(&ready); err != nil || !ready {
		return errors.New("worker schema or privileges unavailable")
	}
	return nil
}
