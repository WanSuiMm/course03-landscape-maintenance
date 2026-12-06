-- Run as the owner in the isolated course database.
BEGIN;
CREATE OR REPLACE VIEW course03_greening.v_published_adoptions AS
SELECT application_id, agreement_code, target_type, target_name, signed_at, fulfillment_cycle
FROM course03_greening.v_adoption_public_register
WHERE is_public IS TRUE;

DO $$
DECLARE role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY[
        'course03_db_admin', 'course03_db_resource', 'course03_db_crew',
        'course03_db_plant', 'course03_db_facility', 'course03_db_agency', 'course03_db_public'
    ] LOOP
        IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('CREATE ROLE %I LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE', role_name);
        END IF;
        EXECUTE format('GRANT USAGE ON SCHEMA course03_greening TO %I', role_name);
    END LOOP;
END;
$$;

REVOKE ALL ON SCHEMA course03_greening FROM PUBLIC;
GRANT SELECT ON
    course03_greening.v_green_space_resource_summary, course03_greening.v_ancient_tree_health,
    course03_greening.v_plant_configuration
TO course03_db_resource, course03_db_admin;
GRANT SELECT ON
    course03_greening.v_work_order_queue, course03_greening.v_crew_work_order_performance,
    course03_greening.v_work_order_material_cost
TO course03_db_crew, course03_db_admin;
GRANT SELECT ON
    course03_greening.v_pest_incidence_summary, course03_greening.v_pest_treatment_followup,
    course03_greening.v_pest_annual_trend
TO course03_db_plant, course03_db_admin;
GRANT SELECT ON
    course03_greening.v_green_space_water_monthly, course03_greening.v_irrigation_facility_status,
    course03_greening.v_open_facility_repairs
TO course03_db_facility, course03_db_admin;
GRANT SELECT ON
    course03_greening.v_adoption_public_register, course03_greening.v_adoption_fulfillment_summary,
    course03_greening.v_public_feedback_queue
TO course03_db_agency, course03_db_admin;
GRANT SELECT ON course03_greening.v_published_adoptions
TO course03_db_public, course03_db_agency, course03_db_admin;
COMMIT;
