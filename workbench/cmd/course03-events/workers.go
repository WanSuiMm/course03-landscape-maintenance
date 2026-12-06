package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const relayBatchSQL = `
WITH candidates AS MATERIALIZED (
	SELECT event_id
	FROM course03_greening.work_order_event_outbox
	WHERE relayed_at IS NULL
	ORDER BY event_id
	LIMIT $1
	FOR UPDATE SKIP LOCKED
), claimed AS (
	UPDATE course03_greening.work_order_event_outbox AS outbox
	SET relayed_at = statement_timestamp()
	FROM candidates
	WHERE outbox.event_id = candidates.event_id
	RETURNING outbox.event_id, outbox.work_order_id, outbox.event_type,
		outbox.from_status, outbox.to_status, outbox.occurred_at
), ledger_rows AS (
	INSERT INTO course03_greening.work_order_event_ledger
		(outbox_event_id, work_order_id, event_type, from_status, to_status, occurred_at)
	SELECT event_id, work_order_id, event_type, from_status, to_status, occurred_at
	FROM claimed
	RETURNING outbox_event_id
), receipt_rows AS (
	INSERT INTO course03_greening.work_order_event_relay_receipts (outbox_event_id)
	SELECT outbox_event_id FROM ledger_rows
	RETURNING outbox_event_id
)
SELECT count(*)::integer FROM receipt_rows`

const analyticsBatchSQL = `
WITH candidates AS MATERIALIZED (
	SELECT outbox_event_id
	FROM course03_greening.work_order_event_ledger AS ledger
	WHERE projected_at IS NULL
	ORDER BY ledger.outbox_event_id
	LIMIT $1
	FOR UPDATE SKIP LOCKED
), claimed AS (
	UPDATE course03_greening.work_order_event_ledger AS ledger
	SET projected_at = statement_timestamp()
	FROM candidates
	WHERE ledger.outbox_event_id = candidates.outbox_event_id
	RETURNING ledger.outbox_event_id, ledger.event_type, ledger.from_status,
		ledger.to_status, ledger.occurred_at
), newly_applied AS (
	INSERT INTO course03_greening.work_order_event_analytics_applied (outbox_event_id)
	SELECT outbox_event_id FROM claimed
	ON CONFLICT (outbox_event_id) DO NOTHING
	RETURNING outbox_event_id
), deltas AS (
	SELECT (candidates.occurred_at AT TIME ZONE 'UTC')::date AS event_day,
		candidates.event_type,
		coalesce(candidates.from_status, '') AS from_status,
		candidates.to_status,
		count(*)::bigint AS event_count,
		min(candidates.occurred_at) AS first_occurred_at,
		max(candidates.occurred_at) AS last_occurred_at
	FROM claimed AS candidates
	JOIN newly_applied USING (outbox_event_id)
	GROUP BY 1, 2, 3, 4
), upserted AS (
	INSERT INTO course03_greening.work_order_event_analytics_counts AS current_counts
		(event_day, event_type, from_status, to_status, event_count,
		 first_occurred_at, last_occurred_at)
	SELECT event_day, event_type, from_status, to_status, event_count,
		first_occurred_at, last_occurred_at
	FROM deltas
	ON CONFLICT (event_day, event_type, from_status, to_status)
	DO UPDATE SET
		event_count = current_counts.event_count + EXCLUDED.event_count,
		first_occurred_at = least(current_counts.first_occurred_at, EXCLUDED.first_occurred_at),
		last_occurred_at = greatest(current_counts.last_occurred_at, EXCLUDED.last_occurred_at)
	RETURNING 1
)
SELECT count(*)::integer
FROM newly_applied
CROSS JOIN (SELECT count(*) FROM upserted) AS projection_write`

func relayBatch(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	return applyBatch(ctx, pool, relayBatchSQL)
}

func analyticsBatch(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	return applyBatch(ctx, pool, analyticsBatchSQL)
}

func applyBatch(ctx context.Context, pool *pgxpool.Pool, statement string) (int, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return 0, errors.New("cannot begin batch transaction")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	var processed int
	if err := tx.QueryRow(ctx, statement, batchSize).Scan(&processed); err != nil {
		return 0, errors.New("batch query failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, errors.New("cannot commit batch transaction")
	}
	return processed, nil
}
