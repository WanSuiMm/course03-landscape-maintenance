package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

const statsSelect = `SELECT status, maintenance_type, count() AS count
FROM course03_statistics.work_orders
GROUP BY status, maintenance_type
ORDER BY status, maintenance_type`

const statsQuery = statsSelect + "\nFORMAT TabSeparated"
const statsJSONQuery = statsSelect + "\nSETTINGS output_format_json_quote_64bit_integers = 0\nFORMAT JSONEachRow"

type clickhouse struct {
	client   *http.Client
	endpoint *url.URL
	user     string
	password string
}

func (c clickhouse) query(ctx context.Context, query string, data []byte) ([]byte, error) {
	endpoint := *c.endpoint
	params := url.Values{"wait_end_of_query": {"1"}}
	body := strings.NewReader(query)
	var payload io.Reader = body
	if data != nil {
		params.Set("query", query)
		payload = bytes.NewReader(data)
	}
	endpoint.RawQuery = params.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), payload)
	if err != nil {
		return nil, errors.New("could not construct ClickHouse request")
	}
	request.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if c.user != "" {
		request.SetBasicAuth(c.user, c.password)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("ClickHouse request failed: %w", err)
	}
	defer response.Body.Close()
	const maxResponse = 64 << 10
	result, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("read ClickHouse response: %w", err)
	}
	if len(result) > maxResponse {
		return nil, errors.New("ClickHouse response exceeds limit")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ClickHouse HTTP %d: %.512s", response.StatusCode, bytes.TrimSpace(result))
	}
	return result, nil
}

func syncSnapshot(ctx context.Context, c clickhouse, dsn string) (int, error) {
	if dsn == "" {
		return 0, errors.New("COURSE03_PG_DSN is required for sync")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return 0, errors.New("could not connect to the PostgreSQL statistics source")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, fmt.Errorf("begin read-only transaction: %w", err)
	}
	defer tx.Rollback(context.Background())
	// Serialize syncs from this database before reading the source snapshot.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1639093126, 3)"); err != nil {
		return 0, fmt.Errorf("lock snapshot refresh: %w", err)
	}
	const tableDef = " (status LowCardinality(String), maintenance_type LowCardinality(String))" +
		" ENGINE = MergeTree ORDER BY (status, maintenance_type)"
	setup := []string{
		"CREATE DATABASE IF NOT EXISTS course03_statistics ENGINE = Atomic",
		"CREATE TABLE IF NOT EXISTS course03_statistics.work_orders" + tableDef,
		"CREATE TABLE IF NOT EXISTS course03_statistics.work_orders_staging" + tableDef,
		"TRUNCATE TABLE course03_statistics.work_orders_staging",
	}
	for _, query := range setup {
		if _, err := c.query(ctx, query, nil); err != nil {
			return 0, err
		}
	}

	rows, err := tx.Query(ctx, "SELECT status, maintenance_type FROM course03_greening.work_orders")
	if err != nil {
		return 0, fmt.Errorf("read PostgreSQL work orders: %w", err)
	}
	defer rows.Close()
	type snapshotRow struct {
		Status          string `json:"status"`
		MaintenanceType string `json:"maintenance_type"`
	}
	var batch bytes.Buffer
	encoder := json.NewEncoder(&batch)
	const batchSize = 5000
	const insert = "INSERT INTO course03_statistics.work_orders_staging FORMAT JSONEachRow"
	var total int
	for rows.Next() {
		var row snapshotRow
		if err := rows.Scan(&row.Status, &row.MaintenanceType); err != nil {
			return 0, fmt.Errorf("decode PostgreSQL work order: %w", err)
		}
		if err := encoder.Encode(row); err != nil {
			return 0, err
		}
		total++
		if total%batchSize == 0 {
			if _, err := c.query(ctx, insert, batch.Bytes()); err != nil {
				return 0, err
			}
			batch.Reset()
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read PostgreSQL snapshot: %w", err)
	}
	if batch.Len() != 0 {
		if _, err := c.query(ctx, insert, batch.Bytes()); err != nil {
			return 0, err
		}
	}
	if _, err := c.query(ctx, "EXCHANGE TABLES course03_statistics.work_orders AND course03_statistics.work_orders_staging", nil); err != nil {
		return 0, err
	}
	// Rollback releases the advisory lock; PostgreSQL was only ever read.
	return total, nil
}

func run(args []string, out io.Writer) error {
	if len(args) != 1 || args[0] != "sync" && args[0] != "stats" && args[0] != "serve" {
		return errors.New("usage: course03-clickhouse sync|stats|serve")
	}
	endpoint, err := url.Parse(os.Getenv("COURSE03_CLICKHOUSE_URL"))
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		endpoint.Scheme != "https" && endpoint.Scheme != "http" {
		return errors.New("COURSE03_CLICKHOUSE_URL must be a plain HTTP(S) endpoint without credentials or parameters")
	}
	user := os.Getenv("COURSE03_CLICKHOUSE_USER")
	password := os.Getenv("COURSE03_CLICKHOUSE_PASSWORD")
	if user == "" && password != "" {
		return errors.New("COURSE03_CLICKHOUSE_USER is required when a password is configured")
	}
	switch endpoint.Hostname() {
	case "127.0.0.1", "::1", "localhost":
	default:
		if endpoint.Scheme != "https" {
			return errors.New("a non-loopback ClickHouse endpoint requires HTTPS")
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	c := clickhouse{client: client, endpoint: endpoint, user: user, password: password}
	if args[0] == "sync" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		count, err := syncSnapshot(ctx, c, os.Getenv("COURSE03_PG_DSN"))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "published %d work orders\n", count)
		return err
	}
	if args[0] == "serve" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return serveStatistics(ctx, os.Getenv("COURSE03_STATS_LISTEN"), os.Getenv("COURSE03_STATS_TOKEN"), c, os.Getenv("COURSE03_PG_DSN"), out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := c.query(ctx, statsQuery, nil)
	if err != nil {
		return err
	}
	_, err = out.Write(result)
	return err
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
