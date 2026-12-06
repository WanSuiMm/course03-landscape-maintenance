-- Apply after 001_schema.sql, as the schema owner. Pass a dedicated existing
-- nonsuperuser login via psql -v p3_role=course03_p3 -v ON_ERROR_STOP=1.
BEGIN;

GRANT USAGE ON SCHEMA course03_greening TO :"p3_role";
GRANT USAGE ON SEQUENCE course03_greening.work_orders_id_seq TO :"p3_role";
GRANT SELECT (id, code, name, district_id, maintenance_unit_id, maintenance_grade,
              space_type, area_m2, updated_at)
    ON course03_greening.green_spaces TO :"p3_role";
GRANT SELECT (id, name) ON course03_greening.administrative_districts TO :"p3_role";
GRANT SELECT (id, name) ON course03_greening.maintenance_units TO :"p3_role";
GRANT SELECT (id, display_name, staff_category, is_active, updated_at)
    ON course03_greening.staff_members TO :"p3_role";
GRANT SELECT (id, code, name, maintenance_unit_id, is_active, updated_at)
    ON course03_greening.maintenance_teams TO :"p3_role";
GRANT SELECT (id, code, species_name, health_status, green_space_id,
              age_years, detailed_location, updated_at)
    ON course03_greening.ancient_trees TO :"p3_role";
GRANT SELECT (id, pest_type_id, green_space_id, severity,
              affected_area_m2, affected_plant_count, updated_at)
    ON course03_greening.pest_observations TO :"p3_role";
GRANT SELECT (id, code, common_name) ON course03_greening.pest_types TO :"p3_role";
GRANT SELECT (id, code, facility_type, green_space_id, operational_status,
              covered_area_m2, updated_at)
    ON course03_greening.irrigation_facilities TO :"p3_role";
GRANT SELECT (id, facility_id, disposition, issue_description, completed_at, inspected_at)
    ON course03_greening.facility_inspections TO :"p3_role";
GRANT SELECT (id, target_type, green_space_id, ancient_tree_id, facility_id,
              term_years, applied_at, review_status)
    ON course03_greening.adoption_applications TO :"p3_role";
GRANT SELECT (id, feedback_type, status, location_description, updated_at)
    ON course03_greening.public_feedback TO :"p3_role";

GRANT SELECT (id, title, status, maintenance_type, green_space_id, assigned_team_id,
              detail, plan_id, required_due_at, updated_at, assigned_at, started_at,
              completed_at, accepted_at, accepted_by, acceptance_result,
              rework_of_order_id, review_note),
      INSERT (green_space_id, assigned_team_id, maintenance_type, title, detail,
              plan_id, required_due_at, rework_of_order_id),
      UPDATE (status, updated_at, assigned_at, started_at, completed_at,
              accepted_at, accepted_by, acceptance_result, review_note)
    ON course03_greening.work_orders TO :"p3_role";

COMMIT;
