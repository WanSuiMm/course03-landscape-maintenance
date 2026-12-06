-- This schema is owned exclusively by the Go ContentPlatform store. Open uses
-- the isolated sf_go_v1 schema by default and refuses to adopt non-empty
-- unmanaged schemas. It is not a migration of the Java, Python, or SearchForge
-- retrieval databases.
-- +statement
CREATE TABLE users (
    user_id VARCHAR(100) PRIMARY KEY,
    display_name VARCHAR(200) NOT NULL,
    created_at VARCHAR(128) NOT NULL
);
-- +statement
CREATE TABLE auth_credentials (
    user_id VARCHAR(100) PRIMARY KEY REFERENCES users(user_id) ON DELETE CASCADE,
    password_hash VARCHAR(512) NOT NULL,
    created_at VARCHAR(128) NOT NULL
);
-- +statement
CREATE TABLE auth_sessions (
    token_hash CHAR(64) PRIMARY KEY,
    user_id VARCHAR(100) NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    created_at VARCHAR(128) NOT NULL,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL
);
-- +statement
CREATE INDEX auth_sessions_by_user_expiry ON auth_sessions(user_id, expires_at);
-- +statement
CREATE INDEX auth_sessions_by_expiry ON auth_sessions(expires_at);
-- +statement
CREATE TABLE follows (
    follower_id VARCHAR(100) NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    followee_id VARCHAR(100) NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    created_at VARCHAR(128) NOT NULL,
    PRIMARY KEY (follower_id, followee_id),
    CHECK (follower_id <> followee_id)
);
-- +statement
CREATE INDEX follows_by_followee_cursor ON follows(followee_id, follower_id);
-- +statement
CREATE TABLE contents (
    content_id VARCHAR(200) PRIMARY KEY,
    content_seq BIGSERIAL NOT NULL UNIQUE,
    author_id VARCHAR(100) NOT NULL REFERENCES users(user_id),
    body TEXT NOT NULL CHECK (char_length(body) BETWEEN 1 AND 20000),
    published_at VARCHAR(128) NOT NULL,
    idempotency_key VARCHAR(200) NOT NULL,
    request_hash CHAR(64) NOT NULL,
    like_count BIGINT NOT NULL DEFAULT 0 CHECK (like_count >= 0),
    search_vector TSVECTOR NOT NULL DEFAULT ''::tsvector,
    UNIQUE (author_id, idempotency_key)
);
-- +statement
CREATE INDEX contents_by_author_seq ON contents(author_id, content_seq);
-- +statement
CREATE INDEX contents_search_vector_gin ON contents USING GIN(search_vector);
-- +statement
CREATE FUNCTION sf_go_content_search_vector_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.search_vector := to_tsvector('simple', NEW.body);
    RETURN NEW;
END;
$$;
-- +statement
CREATE TRIGGER contents_search_vector_change
BEFORE INSERT OR UPDATE OF body ON contents
FOR EACH ROW EXECUTE FUNCTION sf_go_content_search_vector_change();
-- +statement
CREATE TABLE feed_entries (
    user_id VARCHAR(100) NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    content_id VARCHAR(200) NOT NULL REFERENCES contents(content_id) ON DELETE CASCADE,
    published_at VARCHAR(128) NOT NULL,
    PRIMARY KEY (user_id, content_id)
);
-- +statement
CREATE INDEX feed_entries_by_time ON feed_entries(user_id, published_at DESC, content_id DESC);
-- +statement
CREATE TABLE likes (
    user_id VARCHAR(100) NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
    content_id VARCHAR(200) NOT NULL REFERENCES contents(content_id) ON DELETE CASCADE,
    created_at VARCHAR(128) NOT NULL,
    PRIMARY KEY (user_id, content_id)
);
-- +statement
CREATE TABLE projection_events (
    event_id VARCHAR(200) PRIMARY KEY,
    schema_version INTEGER NOT NULL CHECK (schema_version = 1),
    event_type VARCHAR(64) NOT NULL CHECK (event_type IN ('content.published', 'content.withdrawn')),
    content_id VARCHAR(200) NOT NULL,
    version BIGINT NOT NULL CHECK (version >= 1),
    visibility VARCHAR(16) NOT NULL CHECK (visibility IN ('public', 'withdrawn')),
    author_id VARCHAR(100) NOT NULL,
    body TEXT NOT NULL,
    published_at VARCHAR(128) NOT NULL,
    occurred_at VARCHAR(128) NOT NULL,
    UNIQUE (content_id, version),
    CHECK ((event_type = 'content.published' AND visibility = 'public' AND body <> '')
        OR (event_type = 'content.withdrawn' AND visibility = 'withdrawn' AND body = ''))
);
-- +statement
CREATE INDEX projection_events_by_occurred_at ON projection_events(occurred_at, event_id);
-- +statement
CREATE FUNCTION sf_go_projection_event_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'projection events are immutable';
END;
$$;
-- +statement
CREATE TRIGGER projection_events_immutable
BEFORE UPDATE OR DELETE ON projection_events
FOR EACH ROW EXECUTE FUNCTION sf_go_projection_event_immutable();
-- +statement
CREATE TABLE projection_event_receipts (
    consumer_id VARCHAR(200) NOT NULL,
    event_id VARCHAR(200) NOT NULL REFERENCES projection_events(event_id),
    processed_at VARCHAR(128) NOT NULL,
    PRIMARY KEY (consumer_id, event_id)
);
-- +statement
CREATE TABLE feed_fanout_jobs (
    job_id VARCHAR(36) PRIMARY KEY,
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('publish', 'backfill')),
    content_id VARCHAR(200) REFERENCES contents(content_id),
    author_id VARCHAR(100) NOT NULL REFERENCES users(user_id),
    backfill_user_id VARCHAR(100) REFERENCES users(user_id),
    high_water_follower_id VARCHAR(100) NOT NULL DEFAULT '',
    high_water_content_seq BIGINT NOT NULL DEFAULT 0 CHECK (high_water_content_seq >= 0),
    last_follower_id VARCHAR(100) NOT NULL DEFAULT '',
    last_content_seq BIGINT NOT NULL DEFAULT 0 CHECK (last_content_seq >= 0),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT clock_timestamp(),
    available_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT clock_timestamp(),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    status VARCHAR(16) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'claimed', 'done', 'dead')),
    lease_owner VARCHAR(200),
    lease_token CHAR(64),
    lease_until TIMESTAMP WITH TIME ZONE,
    last_error VARCHAR(200),
    CHECK ((status = 'claimed' AND lease_owner IS NOT NULL AND lease_token IS NOT NULL AND lease_until IS NOT NULL)
        OR (status <> 'claimed' AND lease_owner IS NULL AND lease_token IS NULL AND lease_until IS NULL)),
    CHECK ((kind = 'publish' AND content_id IS NOT NULL AND backfill_user_id IS NULL)
        OR (kind = 'backfill' AND content_id IS NULL AND backfill_user_id IS NOT NULL))
);
-- +statement
CREATE INDEX feed_fanout_jobs_ready ON feed_fanout_jobs(status, available_at, created_at, job_id);
-- +statement
CREATE UNIQUE INDEX feed_fanout_publish_once ON feed_fanout_jobs(content_id) WHERE kind = 'publish';
-- +statement
CREATE UNIQUE INDEX feed_fanout_backfill_once
    ON feed_fanout_jobs(backfill_user_id, author_id) WHERE kind = 'backfill';
