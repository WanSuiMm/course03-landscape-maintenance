BEGIN;
CREATE TABLE IF NOT EXISTS course03_greening.workspace_accounts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username text NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9_][a-z0-9_.-]{2,63}$'),
    password_hash text NOT NULL CHECK (length(password_hash) = 60 AND left(password_hash, 4) IN ('$2a$', '$2b$', '$2y$')),
    role text NOT NULL CHECK (role IN ('viewer', 'dispatcher', 'reviewer')),
    reviewer_id bigint REFERENCES course03_greening.staff_members(id) ON DELETE RESTRICT,
    is_active boolean NOT NULL DEFAULT true,
    failed_attempts smallint NOT NULL DEFAULT 0 CHECK (failed_attempts BETWEEN 0 AND 5),
    locked_until timestamptz,
    CHECK ((role = 'reviewer') = (reviewer_id IS NOT NULL))
);
CREATE TABLE IF NOT EXISTS course03_greening.workspace_sessions (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    account_id bigint NOT NULL REFERENCES course03_greening.workspace_accounts(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    last_seen_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (last_seen_at >= created_at)
);
CREATE INDEX IF NOT EXISTS ix_course03_session_last_seen
    ON course03_greening.workspace_sessions(last_seen_at);
REVOKE ALL ON course03_greening.workspace_accounts, course03_greening.workspace_sessions FROM PUBLIC;
GRANT SELECT ON course03_greening.workspace_accounts TO :"p3_role";
GRANT UPDATE (failed_attempts, locked_until) ON course03_greening.workspace_accounts TO :"p3_role";
GRANT SELECT, DELETE ON course03_greening.workspace_sessions TO :"p3_role";
GRANT INSERT (token_hash, account_id), UPDATE (last_seen_at)
    ON course03_greening.workspace_sessions TO :"p3_role";
COMMIT;
