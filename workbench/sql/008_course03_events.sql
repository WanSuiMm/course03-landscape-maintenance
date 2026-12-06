-- Apply after 002_seed.sql. Existing fixture work orders are not backfilled.
BEGIN;
SET LOCAL search_path TO course03_greening, pg_catalog;

CREATE TABLE IF NOT EXISTS course03_greening.work_order_event_outbox (
    event_id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    work_order_id  bigint NOT NULL,
    event_type     text NOT NULL CHECK (event_type IN ('work_order.created', 'work_order.status_changed')),
    from_status    text,
    to_status      text NOT NULL,
    occurred_at    timestamptz NOT NULL DEFAULT clock_timestamp(),
    relayed_at     timestamptz,
    CHECK (
        (event_type = 'work_order.created' AND from_status IS NULL)
        OR (event_type = 'work_order.status_changed'
            AND from_status IS NOT NULL AND from_status <> to_status)
    )
);

CREATE INDEX IF NOT EXISTS ix_course03_work_order_outbox_pending
    ON course03_greening.work_order_event_outbox (event_id)
    WHERE relayed_at IS NULL;

CREATE TABLE IF NOT EXISTS course03_greening.work_order_event_ledger (
    outbox_event_id bigint PRIMARY KEY
        REFERENCES course03_greening.work_order_event_outbox(event_id) ON DELETE RESTRICT,
    work_order_id   bigint NOT NULL,
    event_type      text NOT NULL CHECK (event_type IN ('work_order.created', 'work_order.status_changed')),
    from_status     text,
    to_status       text NOT NULL,
    occurred_at     timestamptz NOT NULL,
    recorded_at     timestamptz NOT NULL DEFAULT clock_timestamp(),
    projected_at    timestamptz,
    CHECK (
        (event_type = 'work_order.created' AND from_status IS NULL)
        OR (event_type = 'work_order.status_changed'
            AND from_status IS NOT NULL AND from_status <> to_status)
    )
);

CREATE INDEX IF NOT EXISTS ix_course03_work_order_ledger_pending_projection
    ON course03_greening.work_order_event_ledger (outbox_event_id)
    WHERE projected_at IS NULL;

CREATE TABLE IF NOT EXISTS course03_greening.work_order_event_relay_receipts (
    outbox_event_id bigint PRIMARY KEY
        REFERENCES course03_greening.work_order_event_ledger(outbox_event_id) ON DELETE RESTRICT,
    relayed_at      timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS course03_greening.work_order_event_analytics_applied (
    outbox_event_id bigint PRIMARY KEY
        REFERENCES course03_greening.work_order_event_ledger(outbox_event_id) ON DELETE RESTRICT,
    applied_at      timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS course03_greening.work_order_event_analytics_counts (
    event_day          date NOT NULL,
    event_type         text NOT NULL CHECK (event_type IN ('work_order.created', 'work_order.status_changed')),
    from_status        text NOT NULL,
    to_status          text NOT NULL,
    event_count        bigint NOT NULL CHECK (event_count > 0),
    first_occurred_at  timestamptz NOT NULL,
    last_occurred_at   timestamptz NOT NULL,
    PRIMARY KEY (event_day, event_type, from_status, to_status),
    CHECK (first_occurred_at <= last_occurred_at)
);

CREATE OR REPLACE FUNCTION course03_greening.capture_work_order_event()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, course03_greening, pg_temp
AS $function$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO course03_greening.work_order_event_outbox
            (work_order_id, event_type, from_status, to_status)
        VALUES (NEW.id, 'work_order.created', NULL, NEW.status);
    ELSIF NEW.status IS DISTINCT FROM OLD.status THEN
        INSERT INTO course03_greening.work_order_event_outbox
            (work_order_id, event_type, from_status, to_status)
        VALUES (NEW.id, 'work_order.status_changed', OLD.status, NEW.status);
    END IF;
    RETURN NEW;
END;
$function$;

DROP TRIGGER IF EXISTS trg_course03_work_order_event_outbox
    ON course03_greening.work_orders;
CREATE TRIGGER trg_course03_work_order_event_outbox
AFTER INSERT OR UPDATE OF status ON course03_greening.work_orders
FOR EACH ROW
EXECUTE FUNCTION course03_greening.capture_work_order_event();
REVOKE ALL ON FUNCTION course03_greening.capture_work_order_event() FROM PUBLIC;

COMMENT ON TABLE course03_greening.work_order_event_outbox IS
    'Transactional, PII-free work-order create and status-transition events; relayed_at is delivery metadata.';
COMMENT ON TABLE course03_greening.work_order_event_ledger IS
    'Durable PostgreSQL-only copy of outbox events, unique by source event.';
COMMENT ON TABLE course03_greening.work_order_event_relay_receipts IS
    'Atomic relay receipt for each ledger event.';
COMMENT ON TABLE course03_greening.work_order_event_analytics_applied IS
    'Idempotency receipt for analytics projection application.';
COMMENT ON TABLE course03_greening.work_order_event_analytics_counts IS
    'UTC-day counts by event type and status transition; empty from_status denotes work_order.created.';

REVOKE ALL ON TABLE
    course03_greening.work_order_event_outbox,
    course03_greening.work_order_event_ledger,
    course03_greening.work_order_event_relay_receipts,
    course03_greening.work_order_event_analytics_applied,
    course03_greening.work_order_event_analytics_counts
FROM PUBLIC;

DO $course03_worker_grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'course03_relay') THEN
        EXECUTE 'GRANT USAGE ON SCHEMA course03_greening TO course03_relay';
        EXECUTE 'GRANT SELECT ON course03_greening.work_order_event_outbox TO course03_relay';
        EXECUTE 'GRANT UPDATE (relayed_at) ON course03_greening.work_order_event_outbox TO course03_relay';
        EXECUTE 'GRANT INSERT ON course03_greening.work_order_event_ledger TO course03_relay';
        EXECUTE 'GRANT SELECT (outbox_event_id) ON course03_greening.work_order_event_ledger TO course03_relay';
        EXECUTE 'GRANT INSERT ON course03_greening.work_order_event_relay_receipts TO course03_relay';
        EXECUTE 'GRANT SELECT (outbox_event_id) ON course03_greening.work_order_event_relay_receipts TO course03_relay';
    END IF;

    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'course03_analytics') THEN
        EXECUTE 'GRANT USAGE ON SCHEMA course03_greening TO course03_analytics';
        EXECUTE 'GRANT SELECT ON course03_greening.work_order_event_ledger TO course03_analytics';
        EXECUTE 'GRANT UPDATE (projected_at) ON course03_greening.work_order_event_ledger TO course03_analytics';
        EXECUTE 'GRANT SELECT, INSERT ON course03_greening.work_order_event_analytics_applied TO course03_analytics';
        EXECUTE 'GRANT SELECT ON course03_greening.work_order_event_analytics_counts TO course03_analytics';
        EXECUTE 'GRANT INSERT (event_day, event_type, from_status, to_status, event_count, first_occurred_at, last_occurred_at) ON course03_greening.work_order_event_analytics_counts TO course03_analytics';
        EXECUTE 'GRANT UPDATE (event_count, first_occurred_at, last_occurred_at) ON course03_greening.work_order_event_analytics_counts TO course03_analytics';
    END IF;
END;
$course03_worker_grants$;

COMMIT;
