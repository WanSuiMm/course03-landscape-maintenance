-- Deterministic synthetic fixture only. Do not load these records as production
-- city, staff, team, plan, applicant, agreement, review, or operational data.
-- Every table receives at least 10 rows. Fixed IDs and timestamps make reruns
-- stable; ON CONFLICT leaves existing rows untouched.
BEGIN;
SET LOCAL search_path TO course03_greening, pg_catalog;
SET LOCAL course03.seed_updated_at = '2026-11-01 00:00:00+00';

INSERT INTO administrative_districts (id, code, name, updated_at)
SELECT i, 'FIXTURE-D' || lpad(i::text, 2, '0'), 'Fixture district ' || lpad(i::text, 2, '0'),
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO maintenance_units (id, code, name, district_id, updated_at)
SELECT i, 'FIXTURE-U' || lpad(i::text, 2, '0'), 'Fixture unit ' || lpad(i::text, 2, '0'), i,
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO maintenance_teams (id, code, name, maintenance_unit_id, is_active, updated_at)
SELECT i, 'FIXTURE-T' || lpad(i::text, 2, '0'), 'Fixture team ' || lpad(i::text, 2, '0'), i, true,
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO staff_members (id, staff_code, display_name, staff_category, maintenance_unit_id, updated_at)
SELECT i, 'FIXTURE-S' || lpad(i::text, 2, '0'), 'Fixture staff ' || lpad(i::text, 2, '0'),
       (ARRAY['resource_manager', 'crew_member', 'plant_protection', 'facility_operator', 'reviewer'])[((i - 1) % 5) + 1],
       i, timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO green_spaces
    (id, code, name, space_type, area_m2, district_id, maintenance_grade,
     center_latitude, center_longitude, established_year, maintenance_unit_id, created_at, updated_at)
SELECT i, 'FIXTURE-G' || lpad(i::text, 2, '0'), 'Fixture green space ' || lpad(i::text, 2, '0'),
       (ARRAY['park', 'protective', 'attached', 'production'])[((i - 1) % 4) + 1],
       1000 + i * 100, i, (ARRAY['special', 'level_1', 'level_2'])[((i - 1) % 3) + 1],
       39.900000 + i * 0.001, 116.300000 + i * 0.001, 1950 + i, i,
       timestamptz '2026-01-01 00:00:00+00', timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO plant_species (id, code, common_name, latin_name, updated_at)
SELECT i, 'FIXTURE-P' || lpad(i::text, 2, '0'), 'Fixture plant species ' || lpad(i::text, 2, '0'),
       'Fixture botanical name ' || lpad(i::text, 2, '0'), timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO plant_configurations
    (id, green_space_id, plant_species_id, planted_quantity, planted_area_m2, planted_on, growth_stage, updated_at)
SELECT i, i, i, i * 10, i * 12.5, date '2020-03-01' + i,
       (ARRAY['young', 'mature', 'aging'])[((i - 1) % 3) + 1], timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO ancient_trees
    (id, code, species_name, age_years, protection_grade, health_status, green_space_id,
     detailed_location, rights_owner, recognized_at, updated_at)
SELECT i, 'FIXTURE-AT' || lpad(i::text, 2, '0'), 'Fixture tree species ' || lpad(i::text, 2, '0'),
       70 + i, (ARRAY['level_1', 'level_2', 'level_3', 'famous_tree'])[((i - 1) % 4) + 1],
       (ARRAY['good', 'fair', 'weak', 'critical'])[((i - 1) % 4) + 1],
       CASE WHEN i = 10 THEN NULL ELSE i END,
       'Fixture location ' || lpad(i::text, 2, '0'), 'Fixture owner ' || lpad(i::text, 2, '0'),
       date '2010-01-01' + i, timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO tree_restoration_records
    (id, ancient_tree_id, maintenance_unit_id, restored_at, restoration_plan, notes)
SELECT i, i, i, timestamptz '2025-04-01 09:00:00+00' + i * interval '1 day',
       'Fixture restoration plan ' || lpad(i::text, 2, '0'), 'Fixture record; not an actual intervention'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO maintenance_plans
    (id, code, green_space_id, maintenance_type, cycle_unit, planned_hours,
     responsible_team_id, is_active, effective_from, effective_to, updated_at)
SELECT i, 'FIXTURE-PLAN' || lpad(i::text, 2, '0'), i,
       (ARRAY['pruning', 'weeding', 'fertilizing', 'replanting', 'cleaning', 'winterizing'])[((i - 1) % 6) + 1],
       (ARRAY['week', 'month', 'quarter'])[((i - 1) % 3) + 1], 2.0 + i / 10.0,
       i, true, date '2026-01-01', NULL, timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

-- Fixture orders exercise dispatch/start/finish only. No acceptance decision
-- or due date is fabricated. A real service must require a due date on create.
INSERT INTO work_orders
    (id, title, detail, plan_id, green_space_id, maintenance_type,
     assigned_team_id, required_due_at, status, created_at, updated_at)
SELECT i, NULL, '',
       CASE WHEN i % 2 = 0 THEN i ELSE NULL END, i,
       (ARRAY['pruning', 'weeding', 'fertilizing', 'replanting', 'cleaning', 'winterizing'])[((i - 1) % 6) + 1],
       i, NULL, 'pending_dispatch', timestamptz '2026-01-01 08:00:00+00' + (i - 1) * interval '5 days',
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 9) AS g(i)
ON CONFLICT (id) DO NOTHING;

UPDATE work_orders
SET status = 'dispatched', assigned_at = created_at + interval '1 hour'
WHERE id IN (1, 2, 3, 4, 5, 6, 8, 9) AND status = 'pending_dispatch';

UPDATE work_orders
SET status = 'voided'
WHERE id = 6 AND status = 'dispatched';

UPDATE work_orders
SET status = 'in_progress', started_at = created_at + interval '2 hours'
WHERE id IN (1, 2, 3, 4, 8, 9) AND status = 'dispatched';

UPDATE work_orders
SET status = 'completed', completed_at = created_at + interval '8 hours'
WHERE id IN (1, 2, 3, 8, 9) AND status = 'in_progress';

INSERT INTO work_orders
    (id, title, detail, plan_id, green_space_id, maintenance_type,
     assigned_team_id, required_due_at, status, created_at, updated_at)
VALUES
    (10, NULL, '', NULL, 10, 'cleaning', 10, NULL,
     'pending_dispatch', timestamptz '2026-03-01 08:00:00+00', timestamptz '2026-11-01 00:00:00+00')
ON CONFLICT (id) DO NOTHING;

INSERT INTO work_logs
    (id, work_order_id, staff_member_id, started_at, ended_at, work_description,
     invested_hours, photo_uri, weather_condition, updated_at)
SELECT i, (ARRAY[1, 1, 2, 2, 3, 3, 8, 8, 9, 9])[i], i,
       w.created_at + interval '2 hours' + i * interval '15 minutes',
       w.created_at + interval '3 hours' + i * interval '15 minutes',
       'Fixture work-log entry ' || lpad(i::text, 2, '0'), 0.75 + (i % 3) * 0.25,
       NULL, (ARRAY['clear', 'cloudy', 'light_rain'])[((i - 1) % 3) + 1],
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
JOIN work_orders w ON w.id = (ARRAY[1, 1, 2, 2, 3, 3, 8, 8, 9, 9])[i]
ON CONFLICT (id) DO NOTHING;

INSERT INTO materials (id, code, name, default_unit)
SELECT i, 'FIXTURE-M' || lpad(i::text, 2, '0'), 'Fixture material ' || lpad(i::text, 2, '0'),
       (ARRAY['kg', 'L', 'piece'])[((i - 1) % 3) + 1]
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO work_order_materials (id, work_log_id, material_id, quantity, unit, unit_price)
SELECT i, i, i, 1 + i / 10.0, (ARRAY['kg', 'L', 'piece'])[((i - 1) % 3) + 1], 2.50 + i
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pest_types
    (id, code, common_name, latin_name, host_description, occurrence_pattern,
     hazard_level, susceptible_season, updated_at)
SELECT i, 'FIXTURE-PEST' || lpad(i::text, 2, '0'), 'Fixture pest ' || lpad(i::text, 2, '0'),
       'Fixture pest latin ' || lpad(i::text, 2, '0'), 'Fixture host plants', 'Fixture seasonal pattern',
       (ARRAY['mild', 'moderate', 'severe'])[((i - 1) % 3) + 1],
       (ARRAY['spring', 'summer', 'autumn', 'winter'])[((i - 1) % 4) + 1],
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pest_observations
    (id, green_space_id, plant_species_id, pest_type_id, affected_area_m2,
     affected_plant_count, severity, observed_at, observer_id, image_uri, updated_at)
SELECT i, i, i, i, i * 3.5, i * 2,
       (ARRAY['mild', 'moderate', 'severe'])[((i - 1) % 3) + 1],
       timestamptz '2026-02-01 09:00:00+00' + i * interval '20 days', i, NULL,
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pesticides (id, code, name, active_ingredient, updated_at)
SELECT i, 'FIXTURE-CHEM' || lpad(i::text, 2, '0'), 'Fixture pesticide ' || lpad(i::text, 2, '0'),
       'Fixture active ingredient', timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO pest_treatments
    (id, observation_id, treatment_method, pesticide_id, dosage_quantity, dilution_ratio,
     operated_at, maintenance_unit_id, safe_interval_days, evaluated_at, effect_evaluation)
SELECT i, i, (ARRAY['biological', 'chemical', 'physical'])[((i - 1) % 3) + 1],
       CASE WHEN i % 3 = 2 THEN i ELSE NULL END,
       CASE WHEN i % 3 = 2 THEN 0.5 + i / 10.0 ELSE NULL END,
       CASE WHEN i % 3 = 2 THEN '1:100' ELSE NULL END,
       o.observed_at + interval '1 day', i,
       CASE WHEN i % 3 = 2 THEN 7 ELSE NULL END,
       o.observed_at + interval '9 days',
       (ARRAY['effective', 'partially_effective', 'ineffective'])[((i - 1) % 3) + 1]
FROM generate_series(1, 10) AS g(i)
JOIN pest_observations o ON o.id = i
ON CONFLICT (id) DO NOTHING;

INSERT INTO irrigation_facilities
    (id, code, green_space_id, facility_type, covered_area_m2, commissioned_at,
     operational_status, updated_at)
SELECT i, 'FIXTURE-IF' || lpad(i::text, 2, '0'), i,
       (ARRAY['sprinkler', 'drip', 'water_point', 'reservoir', 'pump_station'])[((i - 1) % 5) + 1],
       i * 100, date '2022-01-01' + i, 'normal', timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO irrigation_logs
    (id, facility_id, started_at, ended_at, irrigation_method, water_volume_m3, water_source, executor_id)
SELECT i, i, timestamptz '2026-01-01 05:00:00+00' + i * interval '30 days',
       timestamptz '2026-01-01 06:00:00+00' + i * interval '30 days',
       (ARRAY['scheduled', 'soil_moisture_triggered'])[((i - 1) % 2) + 1],
       10 + i * 1.25, (ARRAY['municipal', 'reclaimed', 'rainwater'])[((i - 1) % 3) + 1], i
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO facility_inspections
    (id, facility_id, inspected_at, inspector_id, issue_description, disposition, repair_cost, completed_at)
SELECT i, i, timestamptz '2026-04-01 10:00:00+00' + i * interval '10 days', i,
       CASE WHEN i % 3 = 0 OR i IN (2, 7) THEN 'Fixture inspection issue' ELSE NULL END,
       CASE WHEN i % 3 = 0 OR i IN (2, 7) THEN 'transfer_repair'
            WHEN i % 2 = 0 THEN 'handled_on_site'
            ELSE 'no_action' END,
       CASE WHEN i % 3 = 0 OR i IN (2, 7) THEN 25.00 + i ELSE NULL END,
       CASE WHEN i IN (2, 7) THEN NULL
            WHEN i % 3 = 0 THEN timestamptz '2026-04-05 10:00:00+00' + i * interval '10 days'
            ELSE NULL END
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO adoption_applications
    (id, applicant_type, applicant_name, applicant_contact, target_type,
     green_space_id, ancient_tree_id, facility_id, term_years, proposed_amount,
     applied_at, review_status, reviewed_by)
SELECT i, (ARRAY['organization', 'individual'])[((i - 1) % 2) + 1],
       'Fixture applicant ' || lpad(i::text, 2, '0'),
       'fixture-applicant-' || lpad(i::text, 2, '0') || '@example.invalid',
       (ARRAY['green_space', 'ancient_tree', 'irrigation_facility'])[((i - 1) % 3) + 1],
       CASE WHEN (i - 1) % 3 = 0 THEN i ELSE NULL END,
       CASE WHEN (i - 1) % 3 = 1 THEN i ELSE NULL END,
       CASE WHEN (i - 1) % 3 = 2 THEN i ELSE NULL END,
       1 + (i % 3), 1000 + i * 100,
       timestamptz '2026-01-10 12:00:00+00' + i * interval '3 days', 'approved', i
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO adoption_agreements
    (id, code, application_id, signed_at, agreement_amount, fulfillment_cycle, is_public)
SELECT i, 'FIXTURE-AGR' || lpad(i::text, 2, '0'), i,
       timestamptz '2026-02-01 12:00:00+00' + i * interval '3 days', 1000 + i * 100,
       (ARRAY['year', 'quarter'])[((i - 1) % 2) + 1], i % 2 = 0
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO fulfillment_records
    (id, agreement_id, period_number, fulfilled_at, fulfillment_method, fulfillment_detail, confirmed_by)
SELECT i, i, 1, timestamptz '2026-06-01 12:00:00+00' + i * interval '3 days',
       (ARRAY['funds', 'materials', 'volunteer_service'])[((i - 1) % 3) + 1],
       'Fixture fulfillment record ' || lpad(i::text, 2, '0'), i
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO public_feedback
    (id, reporter_name, reporter_contact, feedback_type, location_description,
     latitude, longitude, submitted_at, status, updated_at)
SELECT i, 'Fixture reporter ' || lpad(i::text, 2, '0'),
       'fixture-reporter-' || lpad(i::text, 2, '0') || '@example.invalid',
       (ARRAY['facility_damage', 'pest_or_disease', 'sanitation', 'other'])[((i - 1) % 4) + 1],
       'Fixture location ' || lpad(i::text, 2, '0'), 39.910000 + i * 0.001, 116.310000 + i * 0.001,
       timestamptz '2026-05-01 09:00:00+00' + i * interval '2 days', 'pending',
       timestamptz '2026-11-01 00:00:00+00'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

INSERT INTO feedback_actions (id, feedback_id, action_type, action_at, actor_id, action_note)
SELECT i, i, CASE WHEN i <= 4 THEN 'response' ELSE 'assigned' END,
       timestamptz '2026-05-02 09:00:00+00' + i * interval '2 days', i,
       'Fixture handling record; not an actual response'
FROM generate_series(1, 10) AS g(i)
ON CONFLICT (id) DO NOTHING;

UPDATE public_feedback
SET status = 'in_progress'
WHERE id IN (1, 2, 3, 4) AND status = 'pending';

UPDATE public_feedback
SET status = 'resolved',
    response_content = 'Fixture response; not an actual public-service outcome',
    closed_at = submitted_at + interval '2 days'
WHERE id IN (1, 2, 3, 4) AND status = 'in_progress';

-- Keep identity sequences above explicit fixture IDs without moving an already
-- higher sequence backward.
DO $$
DECLARE
    table_name text;
    sequence_name regclass;
    sequence_last bigint;
    table_max bigint;
BEGIN
    FOREACH table_name IN ARRAY ARRAY[
        'administrative_districts', 'maintenance_units', 'maintenance_teams', 'staff_members',
        'green_spaces', 'plant_species', 'plant_configurations', 'ancient_trees',
        'tree_restoration_records', 'maintenance_plans', 'work_orders', 'work_logs',
        'materials', 'work_order_materials', 'pest_types', 'pest_observations', 'pesticides',
        'pest_treatments', 'irrigation_facilities', 'irrigation_logs', 'facility_inspections',
        'adoption_applications', 'adoption_agreements', 'fulfillment_records',
        'public_feedback', 'feedback_actions'
    ] LOOP
        sequence_name := pg_get_serial_sequence(format('%I.%I', 'course03_greening', table_name), 'id')::regclass;
        EXECUTE format('SELECT max(id) FROM course03_greening.%I', table_name) INTO table_max;
        EXECUTE format('SELECT last_value FROM %s', sequence_name) INTO sequence_last;
        PERFORM setval(sequence_name, GREATEST(COALESCE(table_max, 1), COALESCE(sequence_last, 1)), true);
    END LOOP;
END;
$$;

COMMIT;
