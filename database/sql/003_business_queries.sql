-- Five multi-relation examples. Fixture dates/IDs are illustrative; adapt
-- parameters to the authorized database and reporting period.
SET search_path TO course03_greening, pg_catalog;
SET TIME ZONE 'UTC';

-- 1. Resource ledger by green space, joining district, maintenance unit,
-- plant configuration/species, and ancient-tree ownership without fan-out.
WITH plant_rollup AS (
    SELECT c.green_space_id, count(*) AS species_count,
           sum(c.planted_quantity) AS planted_quantity,
           sum(COALESCE(c.planted_area_m2, 0)) AS planted_area_m2
    FROM plant_configurations c
    JOIN plant_species p ON p.id = c.plant_species_id
    GROUP BY c.green_space_id
), tree_rollup AS (
    SELECT green_space_id, count(*) AS ancient_tree_count
    FROM ancient_trees
    WHERE green_space_id IS NOT NULL
    GROUP BY green_space_id
)
SELECT g.id, g.name, d.name AS district_name, u.name AS maintenance_unit_name,
       g.maintenance_grade, g.area_m2,
       COALESCE(p.species_count, 0) AS species_count,
       COALESCE(p.planted_quantity, 0) AS planted_quantity,
       COALESCE(p.planted_area_m2, 0) AS planted_area_m2,
       COALESCE(t.ancient_tree_count, 0) AS ancient_tree_count
FROM green_spaces g
JOIN administrative_districts d ON d.id = g.district_id
JOIN maintenance_units u ON u.id = g.maintenance_unit_id
LEFT JOIN plant_rollup p ON p.green_space_id = g.id
LEFT JOIN tree_rollup t ON t.green_space_id = g.id
ORDER BY g.area_m2 DESC, g.id
LIMIT 20 OFFSET 0;

-- 2. Crew completion and labor/material KPI. Per-order pre-aggregation avoids
-- multiplying labor hours by the number of material lines; DENSE_RANK supplies
-- the window-function example.
WITH params AS (
    SELECT timestamptz '2026-01-01 00:00:00+00' AS from_at,
           timestamptz '2027-01-01 00:00:00+00' AS to_at
), material_per_log AS (
    SELECT work_log_id, sum(quantity * unit_price) AS material_cost
    FROM work_order_materials
    GROUP BY work_log_id
), per_order AS (
    SELECT l.work_order_id, sum(l.invested_hours) AS logged_hours,
           sum(COALESCE(m.material_cost, 0::numeric)) AS material_cost
    FROM work_logs l
    LEFT JOIN material_per_log m ON m.work_log_id = l.id
    GROUP BY l.work_order_id
), per_team AS (
    SELECT t.id AS team_id, t.name AS team_name,
           count(w.id) AS work_order_count,
           count(w.id) FILTER (WHERE w.status = 'accepted') AS accepted_count,
           avg(o.logged_hours) AS average_logged_hours_per_order,
           COALESCE(sum(o.material_cost), 0::numeric) AS material_cost
    FROM maintenance_teams t
    CROSS JOIN params p
    LEFT JOIN work_orders w ON w.assigned_team_id = t.id
                           AND w.created_at >= p.from_at AND w.created_at < p.to_at
    LEFT JOIN per_order o ON o.work_order_id = w.id
    GROUP BY t.id, t.name
)
SELECT team_id, team_name, work_order_count, accepted_count,
       average_logged_hours_per_order, material_cost,
       dense_rank() OVER (ORDER BY accepted_count DESC, work_order_count DESC, team_id) AS performance_rank
FROM per_team
ORDER BY performance_rank, team_id;

-- 3. Pest exposure by green space and host species. The treatment CTE reduces
-- one-to-many treatment rows before joining, while COUNT(DISTINCT) protects
-- observation counts if the treatment source later changes grain.
WITH treatment_rollup AS (
    SELECT observation_id, count(*) AS treatment_count,
           count(*) FILTER (WHERE effect_evaluation = 'effective') AS effective_treatment_count
    FROM pest_treatments
    GROUP BY observation_id
)
SELECT g.id AS green_space_id, g.name AS green_space_name,
       s.common_name AS host_species, p.common_name AS pest_name,
       count(DISTINCT o.id) AS observation_count,
       sum(COALESCE(o.affected_area_m2, 0)) AS affected_area_m2,
       sum(COALESCE(o.affected_plant_count, 0)) AS affected_plant_count,
       sum(COALESCE(t.treatment_count, 0)) AS treatment_count,
       sum(COALESCE(t.effective_treatment_count, 0)) AS effective_treatment_count
FROM pest_observations o
JOIN green_spaces g ON g.id = o.green_space_id
JOIN plant_species s ON s.id = o.plant_species_id
JOIN pest_types p ON p.id = o.pest_type_id
LEFT JOIN treatment_rollup t ON t.observation_id = o.id
WHERE o.observed_at >= timestamptz '2026-01-01 00:00:00+00'
  AND o.observed_at < timestamptz '2027-01-01 00:00:00+00'
GROUP BY g.id, g.name, s.common_name, p.common_name
ORDER BY affected_area_m2 DESC, observation_count DESC, g.id;

-- 4. Monthly metered water by district, green space, and source. Water is
-- counted once through facility ownership; reclaimed-water ratio is NULL when
-- the denominator is zero rather than silently reporting zero percent.
SELECT d.name AS district_name, g.id AS green_space_id, g.name AS green_space_name,
       date_trunc('month', l.started_at AT TIME ZONE 'UTC')::date AS month_start,
       sum(l.water_volume_m3) AS total_water_m3,
       COALESCE(sum(l.water_volume_m3) FILTER (WHERE l.water_source = 'reclaimed'), 0::numeric) AS reclaimed_water_m3,
       COALESCE(sum(l.water_volume_m3) FILTER (WHERE l.water_source = 'reclaimed'), 0::numeric) /
           NULLIF(sum(l.water_volume_m3), 0) AS reclaimed_water_ratio
FROM irrigation_logs l
JOIN irrigation_facilities f ON f.id = l.facility_id
JOIN green_spaces g ON g.id = f.green_space_id
JOIN administrative_districts d ON d.id = g.district_id
WHERE l.started_at >= timestamptz '2026-01-01 00:00:00+00'
  AND l.started_at < timestamptz '2027-01-01 00:00:00+00'
GROUP BY d.name, g.id, g.name,
         date_trunc('month', l.started_at AT TIME ZONE 'UTC')::date
ORDER BY month_start, district_name, green_space_id;

-- 5. Public adoption register with fulfillment counts and typed target lookup.
-- Contact information is deliberately excluded; COALESCE handles the three
-- mutually exclusive target FKs. LIMIT/OFFSET demonstrates stable pagination.
SELECT ag.code AS agreement_code, a.id AS application_id, a.target_type,
       COALESCE(g.name, tree.code, facility.code, '[missing target]') AS target_name,
       ag.is_public, ag.agreement_amount, ag.fulfillment_cycle,
       count(fr.id) AS fulfilled_period_count,
       max(fr.fulfilled_at) AS last_fulfilled_at
FROM adoption_agreements ag
JOIN adoption_applications a ON a.id = ag.application_id
LEFT JOIN green_spaces g ON g.id = a.green_space_id
LEFT JOIN ancient_trees tree ON tree.id = a.ancient_tree_id
LEFT JOIN irrigation_facilities facility ON facility.id = a.facility_id
LEFT JOIN fulfillment_records fr ON fr.agreement_id = ag.id
GROUP BY ag.id, ag.code, a.id, a.target_type, g.name, tree.code, facility.code,
         ag.is_public, ag.agreement_amount, ag.fulfillment_cycle, ag.signed_at
ORDER BY ag.signed_at DESC, ag.id DESC
LIMIT 20 OFFSET 0;
