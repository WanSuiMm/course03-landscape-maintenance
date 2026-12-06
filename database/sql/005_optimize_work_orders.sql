-- Before/after optimization 2: per-crew workload, logged hours, and material
-- cost. The index candidates and temp views roll back; no data is changed.
\set ON_ERROR_STOP on
\set from_at '2026-01-01 00:00:00+00'
\set to_at '2027-01-01 00:00:00+00'

BEGIN;
SET TRANSACTION ISOLATION LEVEL REPEATABLE READ;
SET LOCAL search_path TO course03_greening, pg_catalog;
SET LOCAL TIME ZONE 'UTC';
DROP INDEX IF EXISTS course03_greening.idx_course03_opt_work_orders_period_team;
DROP INDEX IF EXISTS course03_greening.idx_course03_opt_work_logs_order_cover;
DROP INDEX IF EXISTS course03_greening.idx_course03_opt_materials_log_cover;

-- Baseline: four correlated aggregates repeat work-order/log/material lookups
-- for each team. The separate hour and material subqueries avoid fan-out.
CREATE TEMP VIEW work_orders_before AS
SELECT t.id AS team_id, t.name AS team_name,
       (SELECT count(*)
        FROM work_orders w
        WHERE w.assigned_team_id = t.id
          AND w.created_at >= :'from_at'::timestamptz
          AND w.created_at < :'to_at'::timestamptz) AS work_order_count,
       (SELECT count(*)
        FROM work_orders w
        WHERE w.assigned_team_id = t.id
          AND w.created_at >= :'from_at'::timestamptz
          AND w.created_at < :'to_at'::timestamptz
          AND w.status = 'accepted') AS accepted_count,
       (SELECT avg(per_order.logged_hours)
        FROM (
            SELECT w.id, sum(l.invested_hours) AS logged_hours
            FROM work_orders w
            LEFT JOIN work_logs l ON l.work_order_id = w.id
            WHERE w.assigned_team_id = t.id
              AND w.created_at >= :'from_at'::timestamptz
              AND w.created_at < :'to_at'::timestamptz
            GROUP BY w.id
        ) AS per_order) AS average_logged_hours_per_order,
       (SELECT COALESCE(sum(m.quantity * m.unit_price), 0::numeric)
        FROM work_orders w
        JOIN work_logs l ON l.work_order_id = w.id
        JOIN work_order_materials m ON m.work_log_id = l.id
        WHERE w.assigned_team_id = t.id
          AND w.created_at >= :'from_at'::timestamptz
          AND w.created_at < :'to_at'::timestamptz) AS material_cost
FROM maintenance_teams t;

\echo BASELINE work-order plan (capture this output; no timings are prefilled)
EXPLAIN (ANALYZE, BUFFERS, VERBOSE, SETTINGS)
SELECT * FROM pg_temp.work_orders_before ORDER BY team_id;

-- Candidate indexes support period selection and covering joins for the
-- grouped rewrite. They add storage and write cost; retain only if server
-- measurements justify them.
CREATE INDEX idx_course03_opt_work_orders_period_team
    ON course03_greening.work_orders (created_at, assigned_team_id)
    INCLUDE (id, status);
CREATE INDEX idx_course03_opt_work_logs_order_cover
    ON course03_greening.work_logs (work_order_id)
    INCLUDE (id, invested_hours);
CREATE INDEX idx_course03_opt_materials_log_cover
    ON course03_greening.work_order_materials (work_log_id)
    INCLUDE (quantity, unit_price);

CREATE TEMP VIEW work_orders_after AS
WITH period_orders AS MATERIALIZED (
    SELECT id, assigned_team_id, status
    FROM work_orders
    WHERE created_at >= :'from_at'::timestamptz
      AND created_at < :'to_at'::timestamptz
), material_per_log AS (
    SELECT work_log_id, sum(quantity * unit_price) AS material_cost
    FROM work_order_materials
    GROUP BY work_log_id
), per_order AS (
    SELECT l.work_order_id,
           sum(l.invested_hours) AS logged_hours,
           sum(COALESCE(m.material_cost, 0::numeric)) AS material_cost
    FROM period_orders w
    JOIN work_logs l ON l.work_order_id = w.id
    LEFT JOIN material_per_log m ON m.work_log_id = l.id
    GROUP BY l.work_order_id
), per_team AS (
    SELECT w.assigned_team_id AS team_id,
           count(*) AS work_order_count,
           count(*) FILTER (WHERE w.status = 'accepted') AS accepted_count,
           avg(o.logged_hours) AS average_logged_hours_per_order,
           COALESCE(sum(o.material_cost), 0::numeric) AS material_cost
    FROM period_orders w
    LEFT JOIN per_order o ON o.work_order_id = w.id
    GROUP BY w.assigned_team_id
)
SELECT t.id AS team_id, t.name AS team_name,
       COALESCE(p.work_order_count, 0) AS work_order_count,
       COALESCE(p.accepted_count, 0) AS accepted_count,
       p.average_logged_hours_per_order,
       COALESCE(p.material_cost, 0::numeric) AS material_cost
FROM maintenance_teams t
LEFT JOIN per_team p ON p.team_id = t.id;

\echo REWRITTEN work-order plan with candidate indexes (capture this output)
EXPLAIN (ANALYZE, BUFFERS, VERBOSE, SETTINGS)
SELECT * FROM pg_temp.work_orders_after ORDER BY team_id;

WITH differences AS (
    (SELECT * FROM pg_temp.work_orders_before EXCEPT ALL SELECT * FROM pg_temp.work_orders_after)
    UNION ALL
    (SELECT * FROM pg_temp.work_orders_after EXCEPT ALL SELECT * FROM pg_temp.work_orders_before)
)
SELECT count(*) AS mismatch_rows, count(*) = 0 AS equivalent FROM differences;

ROLLBACK;
