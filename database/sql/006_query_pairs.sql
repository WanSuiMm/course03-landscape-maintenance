\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ;
SET LOCAL search_path TO course03_greening, pg_catalog;
SET LOCAL TIME ZONE 'UTC';

-- R01. District resource area by maintenance grade: join first vs roll up first.
CREATE TEMP VIEW r01_a AS
SELECT d.id, d.name, g.maintenance_grade, count(*) AS sites, sum(g.area_m2) AS area
FROM administrative_districts d JOIN green_spaces g ON g.district_id = d.id
GROUP BY d.id, d.name, g.maintenance_grade;
CREATE TEMP VIEW r01_b AS
SELECT d.id, d.name, s.maintenance_grade, s.sites, s.area
FROM administrative_districts d JOIN (
    SELECT district_id, maintenance_grade, count(*) AS sites, sum(area_m2) AS area
    FROM green_spaces GROUP BY district_id, maintenance_grade
) s ON s.district_id = d.id;

-- R02. Latest restoration per ancient tree, including trees without records.
CREATE TEMP VIEW r02_a AS
SELECT t.id, t.code, g.name AS site, r.id AS restoration_id, r.restored_at
FROM ancient_trees t LEFT JOIN green_spaces g ON g.id = t.green_space_id
LEFT JOIN LATERAL (
    SELECT id, restored_at FROM tree_restoration_records
    WHERE ancient_tree_id = t.id ORDER BY restored_at DESC, id DESC LIMIT 1
) r ON true;
CREATE TEMP VIEW r02_b AS
SELECT t.id, t.code, g.name AS site, r.id AS restoration_id, r.restored_at
FROM ancient_trees t LEFT JOIN green_spaces g ON g.id = t.green_space_id
LEFT JOIN (
    SELECT DISTINCT ON (ancient_tree_id) ancient_tree_id, id, restored_at
    FROM tree_restoration_records ORDER BY ancient_tree_id, restored_at DESC, id DESC
) r ON r.ancient_tree_id = t.id;

-- R03. Find catalog species not yet configured anywhere: anti join vs NOT EXISTS.
CREATE TEMP VIEW r03_a AS
SELECT p.id, p.common_name FROM plant_species p
LEFT JOIN plant_configurations c ON c.plant_species_id = p.id WHERE c.id IS NULL;
CREATE TEMP VIEW r03_b AS
SELECT p.id, p.common_name FROM plant_species p
WHERE NOT EXISTS (SELECT FROM plant_configurations c WHERE c.plant_species_id = p.id);

-- W01. Per-team orders and pass count, preserving teams with zero orders.
CREATE TEMP VIEW w01_a AS
SELECT t.id, t.name, count(w.id) AS orders, count(w.id) FILTER (WHERE w.status = 'accepted') AS passed
FROM maintenance_teams t LEFT JOIN work_orders w ON w.assigned_team_id = t.id
GROUP BY t.id, t.name;
CREATE TEMP VIEW w01_b AS
SELECT t.id, t.name, coalesce(s.orders, 0) AS orders, coalesce(s.passed, 0) AS passed
FROM maintenance_teams t LEFT JOIN (
    SELECT assigned_team_id, count(*) AS orders,
           sum(CASE WHEN status = 'accepted' THEN 1 ELSE 0 END) AS passed
    FROM work_orders GROUP BY assigned_team_id
) s ON s.assigned_team_id = t.id;

-- W02. Work-order labor and material cost; joining detail directly would multiply hours.
CREATE TEMP VIEW w02_a AS
SELECT w.id, coalesce(h.hours, 0) AS hours, coalesce(c.cost, 0) AS cost
FROM work_orders w
LEFT JOIN (SELECT work_order_id, sum(invested_hours) AS hours FROM work_logs GROUP BY work_order_id) h
    ON h.work_order_id = w.id
LEFT JOIN (
    SELECT l.work_order_id, sum(m.quantity * m.unit_price) AS cost
    FROM work_logs l JOIN work_order_materials m ON m.work_log_id = l.id GROUP BY l.work_order_id
) c ON c.work_order_id = w.id;
CREATE TEMP VIEW w02_b AS
SELECT w.id,
       coalesce((SELECT sum(l.invested_hours) FROM work_logs l WHERE l.work_order_id = w.id), 0) AS hours,
       coalesce((SELECT sum(m.quantity * m.unit_price)
                 FROM work_logs l JOIN work_order_materials m ON m.work_log_id = l.id
                 WHERE l.work_order_id = w.id), 0) AS cost
FROM work_orders w;

-- W03. Rejected originals still waiting for a rework order.
CREATE TEMP VIEW w03_a AS
SELECT w.id, t.name AS team, g.name AS site
FROM work_orders w JOIN maintenance_teams t ON t.id = w.assigned_team_id
JOIN green_spaces g ON g.id = w.green_space_id
LEFT JOIN work_orders c ON c.rework_of_order_id = w.id
WHERE w.acceptance_result = 'rejected' AND c.id IS NULL;
CREATE TEMP VIEW w03_b AS
SELECT w.id, t.name AS team, g.name AS site
FROM work_orders w JOIN maintenance_teams t ON t.id = w.assigned_team_id
JOIN green_spaces g ON g.id = w.green_space_id
WHERE w.acceptance_result = 'rejected'
AND NOT EXISTS (SELECT FROM work_orders c WHERE c.rework_of_order_id = w.id);

-- P01. Observations and affected area per pest and site, without mixing plants and m2.
CREATE TEMP VIEW p01_a AS
SELECT g.id AS site_id, p.id AS pest_id, count(*) AS observations, sum(o.affected_area_m2) AS area
FROM pest_observations o JOIN green_spaces g ON g.id = o.green_space_id
JOIN pest_types p ON p.id = o.pest_type_id GROUP BY g.id, p.id;
CREATE TEMP VIEW p01_b AS
SELECT g.id AS site_id, p.id AS pest_id, s.observations, s.area
FROM (
    SELECT green_space_id, pest_type_id, count(*) AS observations, sum(affected_area_m2) AS area
    FROM pest_observations GROUP BY green_space_id, pest_type_id
) s JOIN green_spaces g ON g.id = s.green_space_id JOIN pest_types p ON p.id = s.pest_type_id;

-- P02. Severe observations with no treatment.
CREATE TEMP VIEW p02_a AS
SELECT o.id, p.common_name FROM pest_observations o JOIN pest_types p ON p.id = o.pest_type_id
LEFT JOIN pest_treatments t ON t.observation_id = o.id
WHERE o.severity = 'severe' AND t.id IS NULL;
CREATE TEMP VIEW p02_b AS
SELECT o.id, p.common_name FROM pest_observations o JOIN pest_types p ON p.id = o.pest_type_id
WHERE o.severity = 'severe' AND NOT EXISTS (SELECT FROM pest_treatments t WHERE t.observation_id = o.id);

-- P03. Most recent evaluated treatment per observation; break ties by ID.
CREATE TEMP VIEW p03_a AS
SELECT o.id, t.id AS treatment_id, t.effect_evaluation
FROM pest_observations o LEFT JOIN LATERAL (
    SELECT id, effect_evaluation FROM pest_treatments
    WHERE observation_id = o.id AND evaluated_at IS NOT NULL
    ORDER BY evaluated_at DESC, id DESC LIMIT 1
) t ON true;
CREATE TEMP VIEW p03_b AS
SELECT o.id, t.id AS treatment_id, t.effect_evaluation
FROM pest_observations o LEFT JOIN (
    SELECT id, observation_id, effect_evaluation,
           row_number() OVER (PARTITION BY observation_id ORDER BY evaluated_at DESC, id DESC) AS pos
    FROM pest_treatments WHERE evaluated_at IS NOT NULL
) t ON t.observation_id = o.id AND t.pos = 1;

-- I01. Metered monthly water: NULL ratio for zero usage, not a fictitious zero percent.
CREATE TEMP VIEW i01_a AS
SELECT g.id, date_trunc('month', l.started_at)::date AS month_start, sum(l.water_volume_m3) AS volume,
       coalesce(sum(l.water_volume_m3) FILTER (WHERE l.water_source = 'reclaimed'), 0) /
           nullif(sum(l.water_volume_m3), 0) AS reclaimed_ratio
FROM green_spaces g JOIN irrigation_facilities f ON f.green_space_id = g.id
JOIN irrigation_logs l ON l.facility_id = f.id GROUP BY g.id, 2;
CREATE TEMP VIEW i01_b AS
SELECT g.id, s.month_start, sum(s.volume) AS volume,
       sum(s.reclaimed) / nullif(sum(s.volume), 0) AS reclaimed_ratio
FROM green_spaces g JOIN irrigation_facilities f ON f.green_space_id = g.id
JOIN (
    SELECT facility_id, date_trunc('month', started_at)::date AS month_start,
           sum(water_volume_m3) AS volume,
           sum(CASE WHEN water_source = 'reclaimed' THEN water_volume_m3 ELSE 0 END) AS reclaimed
    FROM irrigation_logs GROUP BY facility_id, 2
) s ON s.facility_id = f.id GROUP BY g.id, s.month_start;

-- I02. Facilities with at least one outstanding repair; no duplicate facility rows.
CREATE TEMP VIEW i02_a AS
SELECT DISTINCT f.id, f.code, g.name FROM irrigation_facilities f
JOIN green_spaces g ON g.id = f.green_space_id JOIN facility_inspections i ON i.facility_id = f.id
WHERE i.disposition = 'transfer_repair' AND i.completed_at IS NULL;
CREATE TEMP VIEW i02_b AS
SELECT f.id, f.code, g.name FROM irrigation_facilities f JOIN green_spaces g ON g.id = f.green_space_id
WHERE EXISTS (SELECT FROM facility_inspections i WHERE i.facility_id = f.id
              AND i.disposition = 'transfer_repair' AND i.completed_at IS NULL);

-- I03. Latest inspection at every facility, including those not yet inspected.
CREATE TEMP VIEW i03_a AS
SELECT f.id, i.id AS inspection_id, i.disposition
FROM irrigation_facilities f LEFT JOIN LATERAL (
    SELECT id, disposition FROM facility_inspections WHERE facility_id = f.id
    ORDER BY inspected_at DESC, id DESC LIMIT 1
) i ON true;
CREATE TEMP VIEW i03_b AS
SELECT f.id, i.id AS inspection_id, i.disposition
FROM irrigation_facilities f LEFT JOIN (
    SELECT DISTINCT ON (facility_id) facility_id, id, disposition
    FROM facility_inspections ORDER BY facility_id, inspected_at DESC, id DESC
) i ON i.facility_id = f.id;

-- S01. Public agreements and fulfillment counts; no applicant identity or contacts.
CREATE TEMP VIEW s01_a AS
SELECT a.id, a.code, p.target_type, count(r.id) AS fulfilled_periods
FROM adoption_agreements a JOIN adoption_applications p ON p.id = a.application_id
LEFT JOIN fulfillment_records r ON r.agreement_id = a.id WHERE a.is_public
GROUP BY a.id, a.code, p.target_type;
CREATE TEMP VIEW s01_b AS
SELECT a.id, a.code, p.target_type,
       (SELECT count(*) FROM fulfillment_records r WHERE r.agreement_id = a.id) AS fulfilled_periods
FROM adoption_agreements a JOIN adoption_applications p ON p.id = a.application_id WHERE a.is_public;

-- S02. Approved applications awaiting an agreement.
CREATE TEMP VIEW s02_a AS
SELECT p.id, p.target_type, p.applied_at FROM adoption_applications p
LEFT JOIN adoption_agreements a ON a.application_id = p.id
WHERE p.review_status = 'approved' AND a.id IS NULL;
CREATE TEMP VIEW s02_b AS
SELECT p.id, p.target_type, p.applied_at FROM adoption_applications p
WHERE p.review_status = 'approved' AND NOT EXISTS (SELECT FROM adoption_agreements a WHERE a.application_id = p.id);

-- S03. Latest non-sensitive feedback activity; tie-break when timestamps match.
CREATE TEMP VIEW s03_a AS
SELECT f.id, f.status, a.action_type, a.action_at FROM public_feedback f LEFT JOIN LATERAL (
    SELECT action_type, action_at FROM feedback_actions WHERE feedback_id = f.id
    ORDER BY action_at DESC, id DESC LIMIT 1
) a ON true;
CREATE TEMP VIEW s03_b AS
SELECT f.id, f.status, a.action_type, a.action_at FROM public_feedback f LEFT JOIN (
    SELECT DISTINCT ON (feedback_id) feedback_id, action_type, action_at
    FROM feedback_actions ORDER BY feedback_id, action_at DESC, id DESC
) a ON a.feedback_id = f.id;

CREATE TEMP TABLE pair_results (pair text PRIMARY KEY, rows_a bigint, rows_b bigint,
                                a_only bigint, b_only bigint);
SELECT format(
    'INSERT INTO pair_results SELECT %1$L, (SELECT count(*) FROM pg_temp.%2$I),
     (SELECT count(*) FROM pg_temp.%3$I),
     (SELECT count(*) FROM (TABLE pg_temp.%2$I EXCEPT ALL TABLE pg_temp.%3$I) AS delta),
     (SELECT count(*) FROM (TABLE pg_temp.%3$I EXCEPT ALL TABLE pg_temp.%2$I) AS delta)',
    pair, pair || '_a', pair || '_b')
FROM unnest(ARRAY['r01','r02','r03','w01','w02','w03','p01','p02','p03','i01','i02','i03','s01','s02','s03']) AS q(pair)
\gexec
SELECT * FROM pair_results ORDER BY pair;
DO $$
BEGIN
    IF (SELECT count(*) FROM pair_results) <> 15
       OR EXISTS (SELECT FROM pair_results WHERE a_only <> 0 OR b_only <> 0) THEN
        RAISE EXCEPTION 'Query pair equivalence check failed';
    END IF;
END;
$$;

-- Optional: collect actual plans for both variants. Alternate first variant
-- between repeated invocations by setting -v pair_order=ba (default: ab).
\if :{?pair_plans}
  \if :pair_plans
    \if :{?pair_order}
    \else
      \set pair_order ab
    \endif
    SELECT format('SELECT %L AS query; EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM pg_temp.%I',
                  pair || '_' || variant, pair || '_' || variant)
    FROM pair_results CROSS JOIN unnest(ARRAY['a','b']) AS v(variant)
    ORDER BY pair, strpos(:'pair_order', variant)
    \gexec
  \endif
\endif
ROLLBACK;
