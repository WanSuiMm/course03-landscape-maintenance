-- Apply only to the password-auth deployment, after 012_password_auth.sql.
-- Pass the dedicated service role with psql -v p3_role=course03_p3.
BEGIN;

CREATE TABLE IF NOT EXISTS course03_greening.work_order_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id bigint REFERENCES course03_greening.workspace_accounts(id) ON DELETE RESTRICT,
    database_login name NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    work_order_id bigint NOT NULL,
    action text NOT NULL CHECK (action IN ('create', 'rework', 'update', 'delete')),
    changed_fields text[] NOT NULL CHECK (cardinality(changed_fields) > 0),
    before_values jsonb NOT NULL,
    after_values jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_course03_audit_order
    ON course03_greening.work_order_audit(work_order_id, id);
REVOKE ALL ON course03_greening.work_order_audit FROM PUBLIC, :"p3_role";

CREATE OR REPLACE FUNCTION course03_greening.audit_work_order()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    actor bigint;
    approved_keys constant text[] := ARRAY[
        'status', 'acceptance_result', 'accepted_by', 'rework_of_order_id',
        'green_space_id', 'assigned_team_id', 'plan_id', 'maintenance_type',
        'assigned_at', 'started_at', 'completed_at', 'accepted_at', 'required_due_at'
    ];
    old_row jsonb := CASE WHEN TG_OP = 'INSERT' THEN '{}'::jsonb ELSE to_jsonb(OLD) END;
    new_row jsonb := CASE WHEN TG_OP = 'DELETE' THEN '{}'::jsonb ELSE to_jsonb(NEW) END;
    fields text[];
    old_audit jsonb;
    new_audit jsonb;
    event_action text;
BEGIN
    IF session_user::text = TG_ARGV[0] THEN
        actor := nullif(current_setting('course03.audit_actor', true), '')::bigint;
        IF actor IS NULL OR actor <= 0 THEN
            RAISE EXCEPTION 'authenticated audit actor required' USING ERRCODE = '42501';
        END IF;
    END IF;

    SELECT array_agg(diff.key ORDER BY diff.key),
           coalesce(jsonb_object_agg(diff.key, diff.old_value)
               FILTER (WHERE diff.key = ANY (approved_keys) AND diff.old_value IS NOT NULL), '{}'::jsonb),
           coalesce(jsonb_object_agg(diff.key, diff.new_value)
               FILTER (WHERE diff.key = ANY (approved_keys) AND diff.new_value IS NOT NULL), '{}'::jsonb)
    INTO fields, old_audit, new_audit
    FROM (
        SELECT key, o.value AS old_value, n.value AS new_value
        FROM jsonb_each(old_row) o FULL JOIN jsonb_each(new_row) n USING (key)
        WHERE o.value IS DISTINCT FROM n.value AND key <> 'updated_at'
    ) diff;
    IF fields IS NULL THEN RETURN NULL; END IF;
    event_action := CASE
        WHEN TG_OP = 'INSERT' AND NEW.rework_of_order_id IS NOT NULL THEN 'rework'
        WHEN TG_OP = 'INSERT' THEN 'create'
        WHEN TG_OP = 'DELETE' THEN 'delete'
        ELSE 'update'
    END;
    INSERT INTO course03_greening.work_order_audit
        (account_id, database_login, work_order_id, action, changed_fields, before_values, after_values)
    VALUES (actor, session_user, coalesce(NEW.id, OLD.id), event_action, fields, old_audit, new_audit);
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION course03_greening.audit_work_order() FROM PUBLIC;

DROP TRIGGER IF EXISTS trg_course03_work_order_audit ON course03_greening.work_orders;
CREATE TRIGGER trg_course03_work_order_audit
AFTER INSERT OR UPDATE OR DELETE ON course03_greening.work_orders
FOR EACH ROW EXECUTE FUNCTION course03_greening.audit_work_order(:'p3_role');

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'course03_db_admin') THEN
        GRANT SELECT ON course03_greening.work_order_audit TO course03_db_admin;
    END IF;
END;
$$;
COMMIT;
