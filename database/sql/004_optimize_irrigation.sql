-- Before/after optimization 1: monthly irrigation totals for one district.
-- Run on an isolated PostgreSQL 15+ database with representative server data.
-- The index and temporary views are rolled back at the end; no data is changed.
\set ON_ERROR_STOP on
\set district_id 1
\set from_at '2026-01-01 00:00:00+00'
\set to_at '2027-01-01 00:00:00+00'

BEGIN;
SET TRANSACTION ISOLATION LEVEL REPEATABLE READ;
SET LOCAL search_path TO course03_greening, pg_catalog;
SET LOCAL TIME ZONE 'UTC';
DROP INDEX IF EXISTS course03_greening.idx_course03_opt_irrigation_time_facility;

-- Baseline: aggregate every district in the time range, materialize, then
-- discard all but the requested district.
CREATE TEMP VIEW irrigation_before AS
WITH monthly_all_districts AS MATERIALIZED (
    SELECT f.green_space_id,
           date_trunc('month', l.started_at AT TIME ZONE 'UTC')::date AS month_start,
           sum(l.water_volume_m3) AS total_water_m3,
           COALESCE(sum(l.water_volume_m3) FILTER (WHERE l.water_source = 'reclaimed'), 0::numeric) AS reclaimed_water_m3
    FROM irrigation_logs l
    JOIN irrigation_facilities f ON f.id = l.facility_id
    WHERE l.started_at >= :'from_at'::timestamptz
      AND l.started_at < :'to_at'::timestamptz
    GROUP BY f.green_space_id,
             date_trunc('month', l.started_at AT TIME ZONE 'UTC')::date
)
SELECT g.id AS green_space_id, g.name AS green_space_name,
       m.month_start, m.total_water_m3, m.reclaimed_water_m3,
       m.reclaimed_water_m3 / NULLIF(m.total_water_m3, 0) AS reclaimed_water_ratio
FROM monthly_all_districts m
JOIN green_spaces g ON g.id = m.green_space_id
WHERE g.district_id = :'district_id'::bigint;

\echo BASELINE irrigation plan (capture this output; no timings are prefilled)
EXPLAIN (ANALYZE, BUFFERS, VERBOSE, SETTINGS)
SELECT * FROM pg_temp.irrigation_before ORDER BY month_start, green_space_id;

-- Candidate: time-leading, covering index plus district filtering before the
-- aggregation. Whether PostgreSQL chooses it depends on real cardinalities.
CREATE INDEX idx_course03_opt_irrigation_time_facility
    ON course03_greening.irrigation_logs (started_at, facility_id)
    INCLUDE (water_volume_m3, water_source);

CREATE TEMP VIEW irrigation_after AS
SELECT g.id AS green_space_id, g.name AS green_space_name,
       date_trunc('month', l.started_at AT TIME ZONE 'UTC')::date AS month_start,
       sum(l.water_volume_m3) AS total_water_m3,
       COALESCE(sum(l.water_volume_m3) FILTER (WHERE l.water_source = 'reclaimed'), 0::numeric) AS reclaimed_water_m3,
       COALESCE(sum(l.water_volume_m3) FILTER (WHERE l.water_source = 'reclaimed'), 0::numeric) /
           NULLIF(sum(l.water_volume_m3), 0) AS reclaimed_water_ratio
FROM irrigation_logs l
JOIN irrigation_facilities f ON f.id = l.facility_id
JOIN green_spaces g ON g.id = f.green_space_id
WHERE g.district_id = :'district_id'::bigint
  AND l.started_at >= :'from_at'::timestamptz
  AND l.started_at < :'to_at'::timestamptz
GROUP BY g.id, g.name, date_trunc('month', l.started_at AT TIME ZONE 'UTC')::date;

\echo REWRITTEN irrigation plan with candidate index (capture this output)
EXPLAIN (ANALYZE, BUFFERS, VERBOSE, SETTINGS)
SELECT * FROM pg_temp.irrigation_after ORDER BY month_start, green_space_id;

WITH differences AS (
    (SELECT * FROM pg_temp.irrigation_before EXCEPT ALL SELECT * FROM pg_temp.irrigation_after)
    UNION ALL
    (SELECT * FROM pg_temp.irrigation_after EXCEPT ALL SELECT * FROM pg_temp.irrigation_before)
)
SELECT count(*) AS mismatch_rows, count(*) = 0 AS equivalent FROM differences;

ROLLBACK;
