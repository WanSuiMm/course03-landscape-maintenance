package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed schema.sql
var postgresSchema string

const (
	defaultSchema       = "sf_go_v1"
	schemaMarkerTable   = "sf_go_schema_migrations"
	schemaVersion       = 1
	sessionTTL          = 24 * time.Hour
	maxFanoutBatch      = 1000
	maxFanoutLease      = time.Hour
	maxFanoutBackoff    = 30 * time.Minute
	defaultFanoutRetry  = time.Second
	maxFanoutAttempts   = 100
	projectionSourceURI = "/v1/content/"
)

var (
	schemaIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	searchToken      = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

// Store owns one isolated PostgreSQL schema. It deliberately has no path to
// the Java/Python databases or to SearchForge's derived retrieval database.
type Store struct {
	db        *sql.DB
	schema    string
	dummyHash string
}

// Open creates a connection scoped to an isolated schema without mutating the
// database. An empty schema selects sf_go_v1; Migrate is the only method that
// creates schema objects. Legacy Java/Python tables are never adopted.
func Open(ctx context.Context, dsn, schema string) (*Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("postgres connection string is required")
	}
	if schema == "" {
		schema = defaultSchema
	}
	if !schemaIdentifier.MatchString(schema) || schema == "public" || schema == "information_schema" || strings.HasPrefix(strings.ToLower(schema), "pg_") {
		return nil, fmt.Errorf("invalid or reserved PostgreSQL schema identifier")
	}

	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		// pgx parse errors may echo the connection string, so keep credentials out
		// of returned errors and logs.
		return nil, errors.New("postgres connection configuration is invalid")
	}
	if config.RuntimeParams == nil {
		config.RuntimeParams = make(map[string]string)
	}
	config.RuntimeParams["search_path"] = quoteIdentifier(schema)

	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	db.SetConnMaxIdleTime(5 * time.Minute)
	closeOnError := func(openErr error) (*Store, error) {
		_ = db.Close()
		return nil, openErr
	}
	if err := db.PingContext(ctx); err != nil {
		return closeOnError(fmt.Errorf("postgres connection failed: %w", err))
	}

	var exists bool
	if err := db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = $1)`, schema).Scan(&exists); err != nil {
		return closeOnError(fmt.Errorf("inspect Go database schema: %w", err))
	}
	if exists {
		managed, err := schemaHasMarker(ctx, db, schema)
		if err != nil {
			return closeOnError(fmt.Errorf("inspect Go database ownership: %w", err))
		}
		if !managed {
			nonempty, err := schemaHasObjects(ctx, db, schema)
			if err != nil {
				return closeOnError(fmt.Errorf("inspect existing schema objects: %w", err))
			}
			if nonempty {
				return closeOnError(errors.New("refusing to open a non-empty schema without the Go ownership marker"))
			}
		}
	}
	dummyHash, err := HashPassword("invalid-account-password")
	if err != nil {
		return closeOnError(errors.New("prepare authentication verifier"))
	}
	return &Store{db: db, schema: schema, dummyHash: dummyHash}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Migrate applies only this store's versioned DDL in one transaction. The
// schema-scoped advisory lock serializes concurrent startup across processes.
func (s *Store) Migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin Go schema migration: %w", err)
	}
	defer tx.Rollback()
	lockKey := "searchforge-content-go:" + s.schema
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return fmt.Errorf("lock Go schema migration: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+quoteIdentifier(s.schema)); err != nil {
		return fmt.Errorf("create isolated Go database schema: %w", err)
	}
	var markerExists bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p')
		)`, s.schema, schemaMarkerTable).Scan(&markerExists); err != nil {
		return fmt.Errorf("check Go schema ownership marker: %w", err)
	}
	if !markerExists {
		nonempty, err := schemaHasObjectsTx(ctx, tx, s.schema)
		if err != nil {
			return fmt.Errorf("inspect schema before migration: %w", err)
		}
		if nonempty {
			return errors.New("refusing to migrate a non-empty schema without the Go ownership marker")
		}
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS sf_go_schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT clock_timestamp()
	)`); err != nil {
		return fmt.Errorf("create Go schema ownership marker: %w", err)
	}
	var version int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM sf_go_schema_migrations`).Scan(&version); err != nil {
		return fmt.Errorf("read Go schema version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, schemaVersion)
	}
	if version == 0 {
		for _, statement := range migrationStatements(postgresSchema) {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("apply Go schema migration: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sf_go_schema_migrations(version) VALUES ($1)`, schemaVersion); err != nil {
			return fmt.Errorf("record Go schema migration: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit Go schema migration: %w", err)
	}
	return nil
}

// Ping verifies both database reachability and that the selected schema was
// explicitly migrated by this Go store before reporting ready.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping PostgreSQL: %w", err)
	}
	var migrated bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sf_go_schema_migrations WHERE version = $1)`, schemaVersion).Scan(&migrated); err != nil {
		return errors.New("Go PostgreSQL schema is not migrated")
	}
	if !migrated {
		return errors.New("Go PostgreSQL schema is not migrated")
	}
	return nil
}

// Register creates the user, password credential, and hashed bearer session in
// one transaction. Session tokens are returned once and never stored raw.
func (s *Store) Register(ctx context.Context, userID, displayName, password string) (Session, error) {
	userID, err := requiredText(userID, "user_id", 100, true)
	if err != nil {
		return Session{}, err
	}
	displayName, err = requiredText(displayName, "display_name", 200, true)
	if err != nil {
		return Session{}, err
	}
	if err := validatePassword(password); err != nil {
		return Session{}, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return Session{}, errors.New("password hashing failed")
	}
	token, err := NewSessionToken()
	if err != nil {
		return Session{}, errors.New("session token generation failed")
	}
	now := time.Now().UTC()
	expires := now.Add(sessionTTL)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, fmt.Errorf("begin user registration: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO users(user_id, display_name, created_at) VALUES ($1, $2, $3)
		ON CONFLICT(user_id) DO NOTHING`, userID, displayName, sortableTimestamp(now))
	if err != nil {
		return Session{}, fmt.Errorf("insert registered user: %w", err)
	}
	created, err := result.RowsAffected()
	if err != nil {
		return Session{}, fmt.Errorf("check registered user insert: %w", err)
	}
	if created != 1 {
		return Session{}, ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO auth_credentials(user_id, password_hash, created_at) VALUES ($1, $2, $3)`,
		userID, hash, sortableTimestamp(now)); err != nil {
		return Session{}, fmt.Errorf("insert authentication credential: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO auth_sessions(token_hash, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4)`,
		TokenHash(token), userID, sortableTimestamp(now), expires); err != nil {
		return Session{}, fmt.Errorf("insert authentication session: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at <= clock_timestamp()`); err != nil {
		return Session{}, fmt.Errorf("clean expired authentication sessions: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Session{}, fmt.Errorf("commit user registration: %w", err)
	}
	return Session{UserID: userID, AccessToken: token, TokenType: "Bearer", ExpiresAt: float64(expires.UnixNano()) / float64(time.Second)}, nil
}

func (s *Store) Login(ctx context.Context, userID, password string) (Session, error) {
	userID, err := requiredText(userID, "user_id", 100, true)
	if err != nil {
		return Session{}, err
	}
	if err := validatePassword(password); err != nil {
		return Session{}, err
	}
	var storedHash string
	queryErr := s.db.QueryRowContext(ctx, `SELECT password_hash FROM auth_credentials WHERE user_id = $1`, userID).Scan(&storedHash)
	if errors.Is(queryErr, sql.ErrNoRows) {
		storedHash = s.dummyHash
	} else if queryErr != nil {
		return Session{}, fmt.Errorf("read authentication credential: %w", queryErr)
	}
	valid := VerifyPassword(password, storedHash)
	if errors.Is(queryErr, sql.ErrNoRows) || !valid {
		return Session{}, ErrUnauthorized
	}
	token, err := NewSessionToken()
	if err != nil {
		return Session{}, errors.New("session token generation failed")
	}
	now := time.Now().UTC()
	expires := now.Add(sessionTTL)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, fmt.Errorf("begin login session: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO auth_sessions(token_hash, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4)`,
		TokenHash(token), userID, sortableTimestamp(now), expires); err != nil {
		return Session{}, fmt.Errorf("insert login session: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at <= clock_timestamp()`); err != nil {
		return Session{}, fmt.Errorf("clean expired authentication sessions: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Session{}, fmt.Errorf("commit login session: %w", err)
	}
	return Session{UserID: userID, AccessToken: token, TokenType: "Bearer", ExpiresAt: float64(expires.UnixNano()) / float64(time.Second)}, nil
}

func (s *Store) Authenticate(ctx context.Context, token string) (string, error) {
	if !validSessionToken(token) {
		return "", ErrUnauthorized
	}
	var userID string
	err := s.db.QueryRowContext(ctx, `
		SELECT user_id FROM auth_sessions WHERE token_hash = $1 AND expires_at > clock_timestamp()`,
		TokenHash(token)).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", fmt.Errorf("authenticate session: %w", err)
	}
	return userID, nil
}

func (s *Store) Revoke(ctx context.Context, token string) error {
	if !validSessionToken(token) {
		return ErrUnauthorized
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_hash = $1`, TokenHash(token))
	if err != nil {
		return fmt.Errorf("revoke authentication session: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check revoked session: %w", err)
	}
	if deleted == 0 {
		return ErrUnauthorized
	}
	return nil
}

func (s *Store) Follow(ctx context.Context, followerID, followeeID string) (FollowResult, error) {
	followerID, err := requiredText(followerID, "follower_id", 100, true)
	if err != nil {
		return FollowResult{}, err
	}
	followeeID, err = requiredText(followeeID, "followee_id", 100, true)
	if err != nil {
		return FollowResult{}, err
	}
	if followerID == followeeID {
		return FollowResult{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FollowResult{}, fmt.Errorf("begin follow: %w", err)
	}
	defer tx.Rollback()
	if err := requireUserTx(ctx, tx, followerID); err != nil {
		return FollowResult{}, err
	}
	// Publish takes the same author row lock before recording its follower
	// high-water mark. This serializes follow backfill against publication.
	if err := lockUserTx(ctx, tx, followeeID); err != nil {
		return FollowResult{}, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO follows(follower_id, followee_id, created_at) VALUES ($1, $2, $3)
		ON CONFLICT(follower_id, followee_id) DO NOTHING`, followerID, followeeID, sortableTimestamp(time.Now().UTC()))
	if err != nil {
		return FollowResult{}, fmt.Errorf("insert follow relationship: %w", err)
	}
	created, err := result.RowsAffected()
	if err != nil {
		return FollowResult{}, fmt.Errorf("check follow relationship: %w", err)
	}
	if created == 1 {
		var contentHighWater int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(content_seq), 0) FROM contents WHERE author_id = $1`, followeeID).Scan(&contentHighWater); err != nil {
			return FollowResult{}, fmt.Errorf("capture follow backfill high-water mark: %w", err)
		}
		jobID, err := randomUUID()
		if err != nil {
			return FollowResult{}, errors.New("fanout job id generation failed")
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO feed_fanout_jobs(job_id, kind, author_id, backfill_user_id, high_water_content_seq)
			VALUES ($1, 'backfill', $2, $3, $4)`, jobID, followeeID, followerID, contentHighWater); err != nil {
			return FollowResult{}, fmt.Errorf("schedule follow backfill: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return FollowResult{}, fmt.Errorf("commit follow: %w", err)
	}
	return FollowResult{FollowerID: followerID, FolloweeID: followeeID, Created: created == 1}, nil
}

func (s *Store) Publish(ctx context.Context, authorID, rawBody, rawIdempotencyKey string) (PublishResult, error) {
	authorID, err := requiredText(authorID, "author_id", 100, true)
	if err != nil {
		return PublishResult{}, err
	}
	body, err := requiredBody(rawBody)
	if err != nil {
		return PublishResult{}, err
	}
	idempotencyKey, err := requiredText(rawIdempotencyKey, "idempotency_key", 200, true)
	if err != nil {
		return PublishResult{}, err
	}
	requestHash, err := publishRequestHash(body)
	if err != nil {
		return PublishResult{}, errors.New("publish request fingerprint failed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PublishResult{}, fmt.Errorf("begin publish: %w", err)
	}
	defer tx.Rollback()
	// This is the same serialization point as Follow's backfill snapshot.
	if err := lockUserTx(ctx, tx, authorID); err != nil {
		return PublishResult{}, err
	}
	prior, err := loadIdempotentContent(ctx, tx, authorID, idempotencyKey)
	if err == nil {
		if prior.requestHash != requestHash {
			return PublishResult{}, ErrConflict
		}
		if err := tx.Commit(); err != nil {
			return PublishResult{}, fmt.Errorf("commit publish replay: %w", err)
		}
		return PublishResult{Content: prior.content, Replayed: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return PublishResult{}, fmt.Errorf("check publish idempotency: %w", err)
	}
	contentID, err := randomUUID()
	if err != nil {
		return PublishResult{}, errors.New("content id generation failed")
	}
	eventID, err := randomUUID()
	if err != nil {
		return PublishResult{}, errors.New("projection event id generation failed")
	}
	jobID, err := randomUUID()
	if err != nil {
		return PublishResult{}, errors.New("fanout job id generation failed")
	}
	publishedAt := sortableTimestamp(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO contents(content_id, author_id, body, published_at, idempotency_key, request_hash)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		contentID, authorID, body, publishedAt, idempotencyKey, requestHash); err != nil {
		return PublishResult{}, fmt.Errorf("insert published content: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO feed_entries(user_id, content_id, published_at) VALUES ($1, $2, $3)
		ON CONFLICT(user_id, content_id) DO NOTHING`, authorID, contentID, publishedAt); err != nil {
		return PublishResult{}, fmt.Errorf("insert author's feed entry: %w", err)
	}
	var followerHighWater string
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(follower_id), '') FROM follows WHERE followee_id = $1`, authorID).Scan(&followerHighWater); err != nil {
		return PublishResult{}, fmt.Errorf("capture publish follower high-water mark: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO feed_fanout_jobs(job_id, kind, content_id, author_id, high_water_follower_id)
		VALUES ($1, 'publish', $2, $3, $4)`, jobID, contentID, authorID, followerHighWater); err != nil {
		return PublishResult{}, fmt.Errorf("schedule content feed fanout: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO projection_events(event_id, schema_version, event_type, content_id, version,
			visibility, author_id, body, published_at, occurred_at)
		VALUES ($1, 1, 'content.published', $2, 1, 'public', $3, $4, $5, $5)`,
		eventID, contentID, authorID, body, publishedAt); err != nil {
		return PublishResult{}, fmt.Errorf("append content projection event: %w", err)
	}
	content, err := loadContent(ctx, tx, contentID)
	if err != nil {
		return PublishResult{}, fmt.Errorf("read published content: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return PublishResult{}, fmt.Errorf("commit content publish: %w", err)
	}
	return PublishResult{Content: content}, nil
}

func (s *Store) Content(ctx context.Context, contentID string) (Content, error) {
	contentID, err := requiredText(contentID, "content_id", 200, true)
	if err != nil {
		return Content{}, err
	}
	content, err := loadContent(ctx, s.db, contentID)
	if errors.Is(err, sql.ErrNoRows) {
		return Content{}, ErrNotFound
	}
	if err != nil {
		return Content{}, fmt.Errorf("read content: %w", err)
	}
	return content, nil
}

func (s *Store) Feed(ctx context.Context, userID string, limit int, cursor string) (FeedPage, error) {
	if limit < 1 || limit > 100 {
		return FeedPage{}, ErrInvalid
	}
	userID, err := requiredText(userID, "user_id", 100, true)
	if err != nil {
		return FeedPage{}, err
	}
	after, err := decodeFeedCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	var rows *sql.Rows
	if after == nil {
		rows, err = s.db.QueryContext(ctx, `
			SELECT c.content_id, c.author_id, u.display_name, c.body, c.published_at, c.like_count
			FROM feed_entries f
			JOIN contents c ON c.content_id = f.content_id
			JOIN users u ON u.user_id = c.author_id
			WHERE f.user_id = $1
			ORDER BY f.published_at DESC, f.content_id DESC LIMIT $2`, userID, limit+1)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT c.content_id, c.author_id, u.display_name, c.body, c.published_at, c.like_count
			FROM feed_entries f
			JOIN contents c ON c.content_id = f.content_id
			JOIN users u ON u.user_id = c.author_id
			WHERE f.user_id = $1 AND
				(f.published_at < $2 OR (f.published_at = $2 AND f.content_id < $3))
			ORDER BY f.published_at DESC, f.content_id DESC LIMIT $4`, userID, after.PublishedAt, after.ContentID, limit+1)
	}
	if err != nil {
		return FeedPage{}, fmt.Errorf("read feed page: %w", err)
	}
	defer rows.Close()
	items := make([]Content, 0, limit+1)
	for rows.Next() {
		item, scanErr := scanContent(rows)
		if scanErr != nil {
			return FeedPage{}, fmt.Errorf("scan feed page: %w", scanErr)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return FeedPage{}, fmt.Errorf("read feed page: %w", err)
	}
	page := FeedPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[len(page.Items)-1]
		next, err := encodeFeedCursor(last)
		if err != nil {
			return FeedPage{}, fmt.Errorf("encode feed cursor: %w", err)
		}
		page.NextCursor = &next
	}
	return page, nil
}

func (s *Store) Search(ctx context.Context, query string, limit int) ([]Content, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	if !utf8.ValidString(query) || strings.ContainsRune(query, '\x00') {
		return nil, ErrInvalid
	}
	query = strings.TrimSpace(query)
	if query == "" || runeCount(query) > 200 {
		return nil, ErrInvalid
	}
	terms := searchToken.FindAllString(strings.ToLower(query), -1)
	if len(terms) == 0 || len(terms) > 20 {
		return nil, ErrInvalid
	}
	tsQuery := strings.Join(terms, " & ")
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.content_id, c.author_id, u.display_name, c.body, c.published_at, c.like_count
		FROM contents c JOIN users u ON u.user_id = c.author_id
		WHERE c.search_vector @@ to_tsquery('simple', $1)
		ORDER BY ts_rank(c.search_vector, to_tsquery('simple', $1)) DESC,
			c.published_at DESC, c.content_id DESC LIMIT $2`, tsQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("search published content: %w", err)
	}
	defer rows.Close()
	items := make([]Content, 0, limit)
	for rows.Next() {
		item, scanErr := scanContent(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan search result: %w", scanErr)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read search results: %w", err)
	}
	return items, nil
}

func (s *Store) Like(ctx context.Context, userID, contentID string) (LikeResult, error) {
	userID, err := requiredText(userID, "user_id", 100, true)
	if err != nil {
		return LikeResult{}, err
	}
	contentID, err = requiredText(contentID, "content_id", 200, true)
	if err != nil {
		return LikeResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LikeResult{}, fmt.Errorf("begin like: %w", err)
	}
	defer tx.Rollback()
	var likeCount int64
	if err := tx.QueryRowContext(ctx, `SELECT like_count FROM contents WHERE content_id = $1 FOR UPDATE`, contentID).Scan(&likeCount); errors.Is(err, sql.ErrNoRows) {
		return LikeResult{}, ErrNotFound
	} else if err != nil {
		return LikeResult{}, fmt.Errorf("lock liked content: %w", err)
	}
	if err := requireUserTx(ctx, tx, userID); err != nil {
		return LikeResult{}, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO likes(user_id, content_id, created_at) VALUES ($1, $2, $3)
		ON CONFLICT(user_id, content_id) DO NOTHING`, userID, contentID, sortableTimestamp(time.Now().UTC()))
	if err != nil {
		return LikeResult{}, fmt.Errorf("insert content like: %w", err)
	}
	added, err := result.RowsAffected()
	if err != nil {
		return LikeResult{}, fmt.Errorf("check content like: %w", err)
	}
	if added == 1 {
		if _, err := tx.ExecContext(ctx, `UPDATE contents SET like_count = like_count + 1 WHERE content_id = $1`, contentID); err != nil {
			return LikeResult{}, fmt.Errorf("increment content like count: %w", err)
		}
		likeCount++
	}
	if err := tx.Commit(); err != nil {
		return LikeResult{}, fmt.Errorf("commit content like: %w", err)
	}
	return LikeResult{Liked: added == 1, LikeCount: likeCount}, nil
}

func (s *Store) PendingProjections(ctx context.Context, consumerID string, limit int) ([]ProjectionEvent, error) {
	consumerID, err := requiredText(consumerID, "consumer_id", 200, false)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.schema_version, e.event_id, e.event_type, e.content_id, e.version,
			e.visibility, e.author_id, e.body, e.published_at, e.occurred_at
		FROM projection_events e
		WHERE NOT EXISTS (
			SELECT 1 FROM projection_event_receipts r
			WHERE r.consumer_id = $1 AND r.event_id = e.event_id
		)
		ORDER BY e.occurred_at ASC, e.event_id ASC LIMIT $2`, consumerID, limit)
	if err != nil {
		return nil, fmt.Errorf("read pending projection events: %w", err)
	}
	defer rows.Close()
	events := make([]ProjectionEvent, 0, limit)
	for rows.Next() {
		var event ProjectionEvent
		if err := rows.Scan(&event.SchemaVersion, &event.EventID, &event.EventType, &event.ContentID,
			&event.Version, &event.Visibility, &event.AuthorID, &event.Body, &event.PublishedAt, &event.OccurredAt); err != nil {
			return nil, fmt.Errorf("scan pending projection event: %w", err)
		}
		event.SourceURI = projectionSourceURI + event.ContentID
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read pending projection events: %w", err)
	}
	return events, nil
}

func (s *Store) AckProjection(ctx context.Context, consumerID, eventID string) error {
	consumerID, err := requiredText(consumerID, "consumer_id", 200, false)
	if err != nil {
		return err
	}
	eventID, err = requiredText(eventID, "event_id", 200, false)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin projection acknowledgement: %w", err)
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM projection_events WHERE event_id = $1)`, eventID).Scan(&exists); err != nil {
		return fmt.Errorf("check projection event: %w", err)
	}
	if !exists {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO projection_event_receipts(consumer_id, event_id, processed_at)
		VALUES ($1, $2, $3) ON CONFLICT(consumer_id, event_id) DO NOTHING`,
		consumerID, eventID, sortableTimestamp(time.Now().UTC())); err != nil {
		return fmt.Errorf("record projection acknowledgement: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit projection acknowledgement: %w", err)
	}
	return nil
}

func (s *Store) Resolve(ctx context.Context, contentIDs []string) ([]SourceDocument, error) {
	if contentIDs == nil || len(contentIDs) > 20 {
		return nil, ErrInvalid
	}
	if len(contentIDs) == 0 {
		return []SourceDocument{}, nil
	}
	seen := make(map[string]struct{}, len(contentIDs))
	args := make([]any, 0, len(contentIDs))
	placeholders := make([]string, 0, len(contentIDs))
	for i, id := range contentIDs {
		if _, err := requiredText(id, "content_id", 200, false); err != nil {
			return nil, err
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, ErrInvalid
		}
		seen[id] = struct{}{}
		args = append(args, id)
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT content_id, author_id, body, published_at FROM contents
		WHERE content_id IN (`+strings.Join(placeholders, ",")+")", args...)
	if err != nil {
		return nil, fmt.Errorf("resolve public source documents: %w", err)
	}
	defer rows.Close()
	index := make(map[string]int, len(contentIDs))
	for i, id := range contentIDs {
		index[id] = i
	}
	documents := make([]SourceDocument, 0, len(contentIDs))
	for rows.Next() {
		var doc SourceDocument
		if err := rows.Scan(&doc.ContentID, &doc.AuthorID, &doc.Body, &doc.PublishedAt); err != nil {
			return nil, fmt.Errorf("scan public source document: %w", err)
		}
		doc.Version = 1
		doc.Visibility = "public"
		doc.SourceURI = projectionSourceURI + doc.ContentID
		documents = append(documents, doc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read public source documents: %w", err)
	}
	sort.Slice(documents, func(i, j int) bool { return index[documents[i].ContentID] < index[documents[j].ContentID] })
	return documents, nil
}

// ClaimFanout claims one available job using row-level SKIP LOCKED. The job
// attempts counter advances at claim time, so a process crash is bounded too.
func (s *Store) ClaimFanout(ctx context.Context, worker string, lease time.Duration, maxAttempts int) (FanoutJob, error) {
	worker, err := requiredText(worker, "worker_id", 200, true)
	if err != nil {
		return FanoutJob{}, err
	}
	if !validLease(lease) || maxAttempts < 1 || maxAttempts > maxFanoutAttempts {
		return FanoutJob{}, ErrInvalid
	}
	token, err := randomHex(32)
	if err != nil {
		return FanoutJob{}, errors.New("fanout lease token generation failed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FanoutJob{}, fmt.Errorf("begin fanout claim: %w", err)
	}
	defer tx.Rollback()
	// Dead-letter a bounded number of jobs whose final lease expired after a
	// worker crashed. Error text is deliberately generic and never stores SQL or
	// caller-supplied error details.
	if _, err := tx.ExecContext(ctx, `
		WITH exhausted AS (
			SELECT job_id FROM feed_fanout_jobs
			WHERE attempts >= $1 AND (
				status = 'pending' OR (status = 'claimed' AND lease_until <= clock_timestamp())
			)
			ORDER BY available_at, created_at, job_id
			FOR UPDATE SKIP LOCKED LIMIT 100
		)
		UPDATE feed_fanout_jobs j SET status = 'dead', lease_owner = NULL,
			lease_token = NULL, lease_until = NULL, last_error = 'maximum fanout attempts reached'
		FROM exhausted x WHERE j.job_id = x.job_id`, maxAttempts); err != nil {
		return FanoutJob{}, fmt.Errorf("dead-letter exhausted fanout jobs: %w", err)
	}
	var job FanoutJob
	err = tx.QueryRowContext(ctx, `
		WITH candidate AS (
			SELECT job_id FROM feed_fanout_jobs
			WHERE attempts < $1 AND (
				(status = 'pending' AND available_at <= clock_timestamp()) OR
				(status = 'claimed' AND lease_until <= clock_timestamp())
			)
			ORDER BY available_at, created_at, job_id
			FOR UPDATE SKIP LOCKED LIMIT 1
		)
		UPDATE feed_fanout_jobs j SET status = 'claimed', attempts = j.attempts + 1,
			lease_owner = $2, lease_token = $3,
			lease_until = clock_timestamp() + ($4 * interval '1 second'), last_error = NULL
		FROM candidate c WHERE j.job_id = c.job_id
		RETURNING j.job_id, j.kind, j.lease_token, j.attempts`,
		maxAttempts, worker, token, lease.Seconds()).Scan(&job.ID, &job.Kind, &job.LeaseToken, &job.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		if commitErr := tx.Commit(); commitErr != nil {
			return FanoutJob{}, fmt.Errorf("commit empty fanout claim: %w", commitErr)
		}
		return FanoutJob{}, ErrNoJobs
	}
	if err != nil {
		return FanoutJob{}, fmt.Errorf("claim feed fanout job: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return FanoutJob{}, fmt.Errorf("commit fanout claim: %w", err)
	}
	return job, nil
}

// ProcessFanoutBatch materializes one bounded cursor page and advances its
// checkpoint in the same transaction. It checks lease liveness both before
// work and in the final guarded update; an expired batch rolls back all rows.
func (s *Store) ProcessFanoutBatch(ctx context.Context, job FanoutJob, batchSize int, lease time.Duration) (BatchResult, error) {
	if job.ID == "" || len(job.ID) > 36 || len(job.LeaseToken) != 64 || batchSize < 1 || batchSize > maxFanoutBatch || !validLease(lease) {
		return BatchResult{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BatchResult{}, fmt.Errorf("begin fanout batch: %w", err)
	}
	defer tx.Rollback()
	var kind, authorID string
	var contentID, backfillUser sql.NullString
	var highFollower, lastFollower string
	var highContent, lastContent int64
	err = tx.QueryRowContext(ctx, `
		SELECT kind, content_id, author_id, backfill_user_id, high_water_follower_id,
			high_water_content_seq, last_follower_id, last_content_seq
		FROM feed_fanout_jobs
		WHERE job_id = $1 AND status = 'claimed' AND lease_token = $2
			AND lease_until > clock_timestamp()
		FOR UPDATE`, job.ID, job.LeaseToken).Scan(&kind, &contentID, &authorID, &backfillUser,
		&highFollower, &highContent, &lastFollower, &lastContent)
	if errors.Is(err, sql.ErrNoRows) {
		return BatchResult{}, ErrLostLease
	}
	if err != nil {
		return BatchResult{}, fmt.Errorf("verify fanout lease: %w", err)
	}
	if job.Kind != "" && job.Kind != kind {
		return BatchResult{}, ErrLostLease
	}

	inserted := int64(0)
	done := false
	var nextFollower string
	var nextContent int64
	switch kind {
	case "publish":
		if !contentID.Valid {
			return BatchResult{}, ErrLostLease
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT follower_id FROM follows
			WHERE followee_id = $1 AND follower_id > $2 AND follower_id <= $3
			ORDER BY follower_id LIMIT $4`, authorID, lastFollower, highFollower, batchSize)
		if err != nil {
			return BatchResult{}, fmt.Errorf("read fanout follower batch: %w", err)
		}
		followers := make([]string, 0, batchSize)
		for rows.Next() {
			var followerID string
			if err := rows.Scan(&followerID); err != nil {
				rows.Close()
				return BatchResult{}, fmt.Errorf("scan fanout follower batch: %w", err)
			}
			followers = append(followers, followerID)
		}
		rowsErr := rows.Err()
		if closeErr := rows.Close(); rowsErr == nil {
			rowsErr = closeErr
		}
		if rowsErr != nil {
			return BatchResult{}, fmt.Errorf("read fanout follower batch: %w", rowsErr)
		}
		done = len(followers) < batchSize
		for _, followerID := range followers {
			result, err := tx.ExecContext(ctx, `
				INSERT INTO feed_entries(user_id, content_id, published_at)
				SELECT $1, c.content_id, c.published_at FROM contents c WHERE c.content_id = $2
				ON CONFLICT(user_id, content_id) DO NOTHING`, followerID, contentID.String)
			if err != nil {
				return BatchResult{}, fmt.Errorf("insert fanout feed row: %w", err)
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return BatchResult{}, fmt.Errorf("count inserted fanout rows: %w", err)
			}
			inserted += changed
			nextFollower = followerID
		}
	case "backfill":
		if !backfillUser.Valid {
			return BatchResult{}, ErrLostLease
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT content_seq, content_id FROM contents
			WHERE author_id = $1 AND content_seq > $2 AND content_seq <= $3
			ORDER BY content_seq LIMIT $4`, authorID, lastContent, highContent, batchSize)
		if err != nil {
			return BatchResult{}, fmt.Errorf("read follow backfill batch: %w", err)
		}
		type backfillContent struct {
			seq int64
			id  string
		}
		contents := make([]backfillContent, 0, batchSize)
		for rows.Next() {
			var item backfillContent
			if err := rows.Scan(&item.seq, &item.id); err != nil {
				rows.Close()
				return BatchResult{}, fmt.Errorf("scan follow backfill batch: %w", err)
			}
			contents = append(contents, item)
		}
		rowsErr := rows.Err()
		if closeErr := rows.Close(); rowsErr == nil {
			rowsErr = closeErr
		}
		if rowsErr != nil {
			return BatchResult{}, fmt.Errorf("read follow backfill batch: %w", rowsErr)
		}
		done = len(contents) < batchSize
		for _, item := range contents {
			result, err := tx.ExecContext(ctx, `
				INSERT INTO feed_entries(user_id, content_id, published_at)
				SELECT $1, c.content_id, c.published_at FROM contents c
				WHERE c.content_id = $2 AND c.content_seq = $3
				ON CONFLICT(user_id, content_id) DO NOTHING`, backfillUser.String, item.id, item.seq)
			if err != nil {
				return BatchResult{}, fmt.Errorf("insert follow backfill row: %w", err)
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return BatchResult{}, fmt.Errorf("count inserted backfill rows: %w", err)
			}
			inserted += changed
			nextContent = item.seq
		}
	default:
		return BatchResult{}, ErrLostLease
	}

	var result sql.Result
	if kind == "publish" {
		result, err = tx.ExecContext(ctx, `
			UPDATE feed_fanout_jobs SET last_follower_id = $3,
				status = CASE WHEN $4 THEN 'done' ELSE 'claimed' END,
				lease_owner = CASE WHEN $4 THEN NULL ELSE lease_owner END,
				lease_token = CASE WHEN $4 THEN NULL ELSE lease_token END,
				lease_until = CASE WHEN $4 THEN NULL ELSE clock_timestamp() + ($5 * interval '1 second') END,
				last_error = NULL
			WHERE job_id = $1 AND status = 'claimed' AND lease_token = $2
				AND lease_until > clock_timestamp()`, job.ID, job.LeaseToken, nextFollower, done, lease.Seconds())
	} else {
		result, err = tx.ExecContext(ctx, `
			UPDATE feed_fanout_jobs SET last_content_seq = $3,
				status = CASE WHEN $4 THEN 'done' ELSE 'claimed' END,
				lease_owner = CASE WHEN $4 THEN NULL ELSE lease_owner END,
				lease_token = CASE WHEN $4 THEN NULL ELSE lease_token END,
				lease_until = CASE WHEN $4 THEN NULL ELSE clock_timestamp() + ($5 * interval '1 second') END,
				last_error = NULL
			WHERE job_id = $1 AND status = 'claimed' AND lease_token = $2
				AND lease_until > clock_timestamp()`, job.ID, job.LeaseToken, nextContent, done, lease.Seconds())
	}
	if err != nil {
		return BatchResult{}, fmt.Errorf("checkpoint fanout batch: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return BatchResult{}, fmt.Errorf("check fanout lease checkpoint: %w", err)
	}
	if changed != 1 {
		return BatchResult{}, ErrLostLease
	}
	if err := tx.Commit(); err != nil {
		return BatchResult{}, fmt.Errorf("commit fanout batch: %w", err)
	}
	return BatchResult{Done: done, Inserted: inserted}, nil
}

// FailFanout releases only the still-live lease owned by job. The supplied
// retry delay is capped defensively, attempts are dead-lettered, and caller
// error text is never persisted because it may contain SQL details or private
// values.
func (s *Store) FailFanout(ctx context.Context, job FanoutJob, _ string, backoff time.Duration, maxAttempts int) error {
	if job.ID == "" || len(job.ID) > 36 || len(job.LeaseToken) != 64 || maxAttempts < 1 || maxAttempts > maxFanoutAttempts {
		return ErrInvalid
	}
	// The worker passes its fully computed retry delay. Apply only a defensive
	// cap here; multiplying again would compound the worker's backoff.
	if backoff <= 0 {
		backoff = defaultFanoutRetry
	}
	if backoff > maxFanoutBackoff {
		backoff = maxFanoutBackoff
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE feed_fanout_jobs SET
			status = CASE WHEN attempts >= $3 THEN 'dead' ELSE 'pending' END,
			available_at = CASE WHEN attempts >= $3 THEN available_at
				ELSE clock_timestamp() + ($4 * interval '1 second') END,
			lease_owner = NULL, lease_token = NULL, lease_until = NULL,
			last_error = 'fanout processing failed'
		WHERE job_id = $1 AND status = 'claimed' AND lease_token = $2
			AND lease_until > clock_timestamp()`, job.ID, job.LeaseToken, maxAttempts, backoff.Seconds())
	if err != nil {
		return fmt.Errorf("release failed fanout lease: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check released fanout lease: %w", err)
	}
	if changed != 1 {
		return ErrLostLease
	}
	return nil
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type contentScanner interface {
	Scan(...any) error
}

type idempotentContent struct {
	content     Content
	requestHash string
}

type cursorValue struct {
	ContentID   string `json:"content_id"`
	PublishedAt string `json:"published_at"`
}

func loadContent(ctx context.Context, q rowQuerier, contentID string) (Content, error) {
	return scanContent(q.QueryRowContext(ctx, `
		SELECT c.content_id, c.author_id, u.display_name, c.body, c.published_at, c.like_count
		FROM contents c JOIN users u ON u.user_id = c.author_id WHERE c.content_id = $1`, contentID))
}

func loadIdempotentContent(ctx context.Context, tx *sql.Tx, authorID, idempotencyKey string) (idempotentContent, error) {
	var prior idempotentContent
	err := tx.QueryRowContext(ctx, `
		SELECT c.content_id, c.author_id, u.display_name, c.body, c.published_at, c.like_count, c.request_hash
		FROM contents c JOIN users u ON u.user_id = c.author_id
		WHERE c.author_id = $1 AND c.idempotency_key = $2`, authorID, idempotencyKey).Scan(
		&prior.content.ContentID, &prior.content.AuthorID, &prior.content.AuthorName,
		&prior.content.Body, &prior.content.PublishedAt, &prior.content.LikeCount, &prior.requestHash)
	return prior, err
}

func scanContent(scanner contentScanner) (Content, error) {
	var content Content
	err := scanner.Scan(&content.ContentID, &content.AuthorID, &content.AuthorName,
		&content.Body, &content.PublishedAt, &content.LikeCount)
	return content, err
}

func requireUserTx(ctx context.Context, tx *sql.Tx, userID string) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE user_id = $1)`, userID).Scan(&exists); err != nil {
		return fmt.Errorf("check user existence: %w", err)
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

func lockUserTx(ctx context.Context, tx *sql.Tx, userID string) error {
	var found string
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM users WHERE user_id = $1 FOR UPDATE`, userID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock author user row: %w", err)
	}
	return nil
}

func requiredText(value, field string, maximum int, trim bool) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
		return "", fmt.Errorf("%w: %s is invalid", ErrInvalid, field)
	}
	if trim {
		value = strings.TrimSpace(value)
	} else if strings.TrimSpace(value) != value {
		return "", fmt.Errorf("%w: %s must not have surrounding whitespace", ErrInvalid, field)
	}
	if value == "" || runeCount(value) > maximum {
		return "", fmt.Errorf("%w: %s is invalid", ErrInvalid, field)
	}
	return value, nil
}

func requiredBody(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, '\x00') || runeCount(raw) > 20000 {
		return "", ErrInvalid
	}
	body := strings.TrimSpace(raw)
	if body == "" || runeCount(body) > 20000 {
		return "", ErrInvalid
	}
	return body, nil
}

func validatePassword(password string) error {
	if !utf8.ValidString(password) || runeCount(password) < 12 || runeCount(password) > 256 {
		return fmt.Errorf("%w: password length is invalid", ErrInvalid)
	}
	return nil
}

func validSessionToken(token string) bool {
	length := runeCount(token)
	if length < 32 || length > 256 || !utf8.ValidString(token) {
		return false
	}
	for _, r := range token {
		if unicode.IsSpace(r) || r == 0 {
			return false
		}
	}
	return true
}

func runeCount(value string) int { return utf8.RuneCountInString(value) }

func sortableTimestamp(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func publishRequestHash(body string) (string, error) {
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(struct {
		Body string `json:"body"`
	}{Body: body}); err != nil {
		return "", err
	}
	value := strings.TrimSuffix(encoded.String(), "\n")
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:]), nil
}

func encodeFeedCursor(last Content) (string, error) {
	encoded, err := json.Marshal(cursorValue{ContentID: last.ContentID, PublishedAt: last.PublishedAt})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

func decodeFeedCursor(encoded string) (*cursorValue, error) {
	if encoded == "" {
		return nil, nil
	}
	if len(encoded) > 1024 {
		return nil, ErrInvalid
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		decoded, err = base64.URLEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, ErrInvalid
	}
	var cursor cursorValue
	if err := json.Unmarshal(decoded, &cursor); err != nil || cursor.ContentID == "" || cursor.PublishedAt == "" ||
		runeCount(cursor.ContentID) > 200 || runeCount(cursor.PublishedAt) > 128 ||
		strings.ContainsRune(cursor.ContentID, '\x00') || strings.ContainsRune(cursor.PublishedAt, '\x00') {
		return nil, ErrInvalid
	}
	return &cursor, nil
}

func validLease(lease time.Duration) bool { return lease > 0 && lease <= maxFanoutLease }

func randomUUID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value[:])
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:], nil
}

func randomHex(bytes int) (string, error) {
	value := make([]byte, bytes)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func quoteIdentifier(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }

func schemaHasMarker(ctx context.Context, db *sql.DB, schema string) (bool, error) {
	var exists bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p')
		)`, schema, schemaMarkerTable).Scan(&exists)
	return exists, err
}

func schemaHasObjects(ctx context.Context, db *sql.DB, schema string) (bool, error) {
	return schemaHasObjectsQuery(ctx, db, schema)
}

func schemaHasObjectsTx(ctx context.Context, tx *sql.Tx, schema string) (bool, error) {
	return schemaHasObjectsQuery(ctx, tx, schema)
}

func schemaHasObjectsQuery(ctx context.Context, q rowQuerier, schema string) (bool, error) {
	var exists bool
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_catalog.pg_class c
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
			UNION ALL
			SELECT 1 FROM pg_catalog.pg_proc p
			JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = $1
			UNION ALL
			SELECT 1 FROM pg_catalog.pg_type t
			JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
			WHERE n.nspname = $1
		)`, schema).Scan(&exists)
	return exists, err
}

func migrationStatements(source string) []string {
	parts := strings.Split(source, "\n-- +statement\n")
	statements := make([]string, 0, len(parts))
	for _, part := range parts {
		statement := strings.TrimSpace(part)
		if statement == "" || strings.HasPrefix(statement, "--") {
			continue
		}
		statements = append(statements, statement)
	}
	return statements
}
