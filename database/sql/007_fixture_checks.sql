\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ;
SET LOCAL search_path TO course03_greening, pg_catalog;
SET LOCAL TIME ZONE 'UTC';

-- This check is for a fresh course database with deterministic seed IDs.
CREATE TEMP TABLE fixture_counts (table_name text PRIMARY KEY, rows bigint);
SELECT format('INSERT INTO fixture_counts SELECT %L, count(*) FROM course03_greening.%I',
              tablename, tablename)
FROM pg_tables WHERE schemaname = 'course03_greening' ORDER BY tablename
\gexec
SELECT * FROM fixture_counts ORDER BY table_name;
DO $$
BEGIN
    IF (SELECT count(*) FROM fixture_counts) <> 26
       OR EXISTS (SELECT FROM fixture_counts WHERE rows < 10) THEN
        RAISE EXCEPTION 'Expected 26 base tables with at least 10 rows each';
    END IF;
END;
$$;

CREATE TEMP TABLE constraint_checks (probe text PRIMARY KEY, sqlstate text);
DO $checks$
DECLARE
    item record;
    actual text;
BEGIN
    FOR item IN
        SELECT * FROM (VALUES
            ('duplicate plant at the same site', '23505',
              $probe$INSERT INTO plant_configurations
                (id, green_space_id, plant_species_id, planted_quantity, growth_stage)
                SELECT -1, green_space_id, plant_species_id, 1, 'young'
                FROM plant_configurations WHERE id = 1$probe$),
            ('pest observation without quantity or area', '23514',
              $probe$UPDATE pest_observations SET affected_area_m2 = NULL, affected_plant_count = NULL
                WHERE id = 1$probe$),
            ('negative irrigation volume', '23514',
              $probe$UPDATE irrigation_logs SET water_volume_m3 = -1 WHERE id = 1$probe$),
            ('adoption target type and target reference disagree', '23514',
              $probe$UPDATE adoption_applications SET target_type = CASE target_type
                WHEN 'green_space' THEN 'ancient_tree' ELSE 'green_space' END WHERE id = 1$probe$),
            ('duplicate fulfillment period', '23505',
              $probe$INSERT INTO fulfillment_records
                (id, agreement_id, period_number, fulfilled_at, fulfillment_method, fulfillment_detail, confirmed_by)
                SELECT -1, agreement_id, period_number, fulfilled_at, fulfillment_method, fulfillment_detail, confirmed_by
                FROM fulfillment_records WHERE id = 1$probe$)
        ) AS cases(probe, expected, statement)
    LOOP
        actual := NULL;
        BEGIN
            EXECUTE item.statement;
        EXCEPTION WHEN OTHERS THEN
            GET STACKED DIAGNOSTICS actual = RETURNED_SQLSTATE;
        END;
        IF actual IS DISTINCT FROM item.expected THEN
            RAISE EXCEPTION 'Probe % expected SQLSTATE %, got %', item.probe, item.expected, actual;
        END IF;
        INSERT INTO constraint_checks VALUES (item.probe, actual);
    END LOOP;
END;
$checks$;
SELECT * FROM constraint_checks ORDER BY probe;
ROLLBACK;
