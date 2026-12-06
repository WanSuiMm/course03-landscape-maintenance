package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func openPostgresIntegrationStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("CONTENTPLATFORM_GO_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("set CONTENTPLATFORM_GO_TEST_DSN to run isolated PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	suffix, err := randomHex(10)
	if err != nil {
		t.Fatalf("generate isolated test schema name: %v", err)
	}
	schema := "sf_go_test_" + suffix
	store, err := Open(ctx, dsn, schema)
	if err != nil {
		t.Fatalf("open isolated PostgreSQL test schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		if _, dropErr := store.db.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+quoteIdentifier(schema)+" CASCADE"); dropErr != nil {
			t.Errorf("drop isolated PostgreSQL test schema: %v", dropErr)
		}
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("close PostgreSQL test store: %v", closeErr)
		}
	})
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("migrate isolated PostgreSQL test schema: %v", err)
	}
	if err := store.Ping(ctx); err != nil {
		t.Fatalf("verify migrated PostgreSQL test schema: %v", err)
	}
	return store, ctx
}

func registerIntegrationUser(t *testing.T, ctx context.Context, store *Store, id string) {
	t.Helper()
	if _, err := store.Register(ctx, id, "Display "+id, "correct horse battery staple"); err != nil {
		t.Fatalf("register integration user: %v", err)
	}
}

func drainIntegrationFanout(t *testing.T, ctx context.Context, store *Store, batchSize int) (batches, inserted int) {
	t.Helper()
	for claimed := 0; claimed < 2000; claimed++ {
		job, err := store.ClaimFanout(ctx, "integration-worker", time.Minute, 8)
		if errors.Is(err, ErrNoJobs) {
			return batches, inserted
		}
		if err != nil {
			t.Fatalf("claim integration fanout: %v", err)
		}
		for page := 0; page < 2000; page++ {
			result, err := store.ProcessFanoutBatch(ctx, job, batchSize, time.Minute)
			if err != nil {
				t.Fatalf("process integration fanout batch: %v", err)
			}
			batches++
			inserted += int(result.Inserted)
			if result.Done {
				break
			}
			if page == 1999 {
				t.Fatal("fanout job did not finish within bounded integration pages")
			}
		}
	}
	t.Fatal("integration fanout queue did not drain within bounded claims")
	return 0, 0
}

func TestPostgresBusinessStoreAuthReplaySearchAndProjection(t *testing.T) {
	store, ctx := openPostgresIntegrationStore(t)
	registered, err := store.Register(ctx, "source-author", "Source Author", "correct horse battery staple")
	if err != nil {
		t.Fatalf("register source author: %v", err)
	}
	if _, err := store.Authenticate(ctx, registered.AccessToken); err != nil {
		t.Fatalf("authenticate registered session: %v", err)
	}
	if _, err := store.Register(ctx, "source-author", "Duplicate", "correct horse battery staple"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate registration error = %v, want ErrConflict", err)
	}
	login, err := store.Login(ctx, "source-author", "correct horse battery staple")
	if err != nil {
		t.Fatalf("login source author: %v", err)
	}
	if err := store.Revoke(ctx, login.AccessToken); err != nil {
		t.Fatalf("revoke login session: %v", err)
	}
	if _, err := store.Authenticate(ctx, login.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked session authentication error = %v, want ErrUnauthorized", err)
	}

	published, err := store.Publish(ctx, "source-author", "  durable searchable phrase  ", "once-1")
	if err != nil {
		t.Fatalf("publish source content: %v", err)
	}
	replayed, err := store.Publish(ctx, "source-author", "durable searchable phrase", "once-1")
	if err != nil || !replayed.Replayed || replayed.Content.ContentID != published.Content.ContentID {
		t.Fatalf("same-key publish replay = %+v, %v", replayed, err)
	}
	if _, err := store.Publish(ctx, "source-author", "different body", "once-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("different-body idempotency error = %v, want ErrConflict", err)
	}
	if got, err := store.Content(ctx, published.Content.ContentID); err != nil || got.Body != "durable searchable phrase" {
		t.Fatalf("read published content = %+v, %v", got, err)
	}
	search, err := store.Search(ctx, "durable phrase", 10)
	if err != nil || len(search) != 1 || search[0].ContentID != published.Content.ContentID {
		t.Fatalf("full-text search = %+v, %v", search, err)
	}
	liked, err := store.Like(ctx, "source-author", published.Content.ContentID)
	if err != nil || !liked.Liked || liked.LikeCount != 1 {
		t.Fatalf("first like = %+v, %v", liked, err)
	}
	liked, err = store.Like(ctx, "source-author", published.Content.ContentID)
	if err != nil || liked.Liked || liked.LikeCount != 1 {
		t.Fatalf("replayed like = %+v, %v", liked, err)
	}

	pending, err := store.PendingProjections(ctx, "consumer-a", 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending projection events = %+v, %v", pending, err)
	}
	event := pending[0]
	if event.SchemaVersion != 1 || event.EventType != "content.published" || event.Visibility != "public" ||
		event.SourceURI != projectionSourceURI+published.Content.ContentID {
		t.Fatalf("unexpected Java-compatible projection event: %+v", event)
	}
	if err := store.AckProjection(ctx, "consumer-a", event.EventID); err != nil {
		t.Fatalf("acknowledge projection event: %v", err)
	}
	if err := store.AckProjection(ctx, "consumer-a", event.EventID); err != nil {
		t.Fatalf("replay projection acknowledgement: %v", err)
	}
	remaining, err := store.PendingProjections(ctx, "consumer-a", 10)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("consumer-a pending after ack = %+v, %v", remaining, err)
	}
	otherConsumer, err := store.PendingProjections(ctx, "consumer-b", 10)
	if err != nil || len(otherConsumer) != 1 {
		t.Fatalf("consumer-b independent pending = %+v, %v", otherConsumer, err)
	}
	if err := store.AckProjection(ctx, "consumer-a", "unknown-event"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown projection ack error = %v, want ErrNotFound", err)
	}
	documents, err := store.Resolve(ctx, []string{published.Content.ContentID})
	if err != nil || len(documents) != 1 || documents[0].SourceURI != event.SourceURI || documents[0].Version != 1 {
		t.Fatalf("resolve source document = %+v, %v", documents, err)
	}
}

func TestPostgresFanoutPagesTakeoverAndLeaseFencing(t *testing.T) {
	store, ctx := openPostgresIntegrationStore(t)
	registerIntegrationUser(t, ctx, store, "page-author")
	const followers = 13
	for i := 0; i < followers; i++ {
		id := fmt.Sprintf("page-follower-%02d", i)
		registerIntegrationUser(t, ctx, store, id)
		if result, err := store.Follow(ctx, id, "page-author"); err != nil || !result.Created {
			t.Fatalf("follow for multipage fixture = %+v, %v", result, err)
		}
	}
	first, err := store.Publish(ctx, "page-author", "first fanout page content", "page-1")
	if err != nil {
		t.Fatalf("publish multipage fixture: %v", err)
	}
	batches, inserted := drainIntegrationFanout(t, ctx, store, 3)
	if batches < 5 || inserted < followers {
		t.Fatalf("multipage fanout batches/inserted = %d/%d, want at least 5/%d", batches, inserted, followers)
	}
	for i := 0; i < followers; i++ {
		id := fmt.Sprintf("page-follower-%02d", i)
		feed, err := store.Feed(ctx, id, 100, "")
		if err != nil || len(feed.Items) != 1 || feed.Items[0].ContentID != first.Content.ContentID {
			t.Fatalf("feed for %s = %+v, %v", id, feed, err)
		}
	}

	second, err := store.Publish(ctx, "page-author", "takeover page content", "page-2")
	if err != nil {
		t.Fatalf("publish takeover fixture: %v", err)
	}
	stale, err := store.ClaimFanout(ctx, "crashed-worker", 100*time.Millisecond, 4)
	if err != nil || stale.Kind != "publish" {
		t.Fatalf("claim takeover fixture = %+v, %v", stale, err)
	}
	// Simulate a worker crash by allowing the database-clock lease to expire.
	time.Sleep(150 * time.Millisecond)
	if _, err := store.ProcessFanoutBatch(ctx, stale, 3, time.Minute); !errors.Is(err, ErrLostLease) {
		t.Fatalf("expired worker batch error = %v, want ErrLostLease", err)
	}
	current, err := store.ClaimFanout(ctx, "replacement-worker", time.Minute, 4)
	if err != nil || current.ID != stale.ID || current.LeaseToken == stale.LeaseToken {
		t.Fatalf("takeover claim = %+v, %v; stale=%+v", current, err, stale)
	}
	if _, err := store.ProcessFanoutBatch(ctx, stale, 3, time.Minute); !errors.Is(err, ErrLostLease) {
		t.Fatalf("stale token batch error = %v, want ErrLostLease", err)
	}
	if err := store.FailFanout(ctx, stale, "sensitive caller details must not persist", time.Second, 4); !errors.Is(err, ErrLostLease) {
		t.Fatalf("stale token failure error = %v, want ErrLostLease", err)
	}
	for {
		result, err := store.ProcessFanoutBatch(ctx, current, 3, time.Minute)
		if err != nil {
			t.Fatalf("replacement worker batch: %v", err)
		}
		if result.Done {
			break
		}
	}
	// The replayed materialization and lease takeover must leave one row per
	// recipient even if the worker's commit outcome was uncertain at crash time.
	for i := 0; i < followers; i++ {
		id := fmt.Sprintf("page-follower-%02d", i)
		feed, err := store.Feed(ctx, id, 100, "")
		if err != nil || len(feed.Items) != 2 || feed.Items[0].ContentID != second.Content.ContentID {
			t.Fatalf("feed after lease takeover for %s = %+v, %v", id, feed, err)
		}
	}
	if _, err := store.Publish(ctx, "page-author", "bounded retry delay", "page-3"); err != nil {
		t.Fatalf("publish retry-delay fixture: %v", err)
	}
	retryJob, err := store.ClaimFanout(ctx, "retry-worker", time.Minute, 4)
	if err != nil || retryJob.Kind != "publish" {
		t.Fatalf("claim retry-delay fixture = %+v, %v", retryJob, err)
	}
	if err := store.FailFanout(ctx, retryJob, "sensitive caller details", 2*maxFanoutBackoff, 4); err != nil {
		t.Fatalf("release retry-delay fixture: %v", err)
	}
	var delaySeconds float64
	var lastError string
	if err := store.db.QueryRowContext(ctx, `
		SELECT EXTRACT(EPOCH FROM (available_at - clock_timestamp()))::double precision, last_error
		FROM feed_fanout_jobs WHERE job_id = $1`, retryJob.ID).Scan(&delaySeconds, &lastError); err != nil {
		t.Fatalf("inspect bounded retry delay: %v", err)
	}
	if delaySeconds > maxFanoutBackoff.Seconds() || delaySeconds < (maxFanoutBackoff-2*time.Second).Seconds() {
		t.Fatalf("retry delay is %.3f seconds, want the defensive %.0f-second cap", delaySeconds, maxFanoutBackoff.Seconds())
	}
	if lastError != "fanout processing failed" || strings.Contains(lastError, "sensitive") {
		t.Fatalf("stored fanout failure detail was not sanitized: %q", lastError)
	}
	if _, err := store.ClaimFanout(ctx, "early-worker", time.Minute, 4); !errors.Is(err, ErrNoJobs) {
		t.Fatalf("claim before retry delay expires = %v, want ErrNoJobs", err)
	}
}

func TestPostgresConcurrentFollowPublishHasNoMissedContent(t *testing.T) {
	store, ctx := openPostgresIntegrationStore(t)
	registerIntegrationUser(t, ctx, store, "race-author")
	const participants = 10
	for i := 0; i < participants; i++ {
		registerIntegrationUser(t, ctx, store, fmt.Sprintf("race-reader-%02d", i))
	}
	start := make(chan struct{})
	errs := make(chan error, participants*2)
	var workers sync.WaitGroup
	for i := 0; i < participants; i++ {
		follower := fmt.Sprintf("race-reader-%02d", i)
		body := fmt.Sprintf("race content %02d", i)
		key := fmt.Sprintf("race-key-%02d", i)
		workers.Add(2)
		go func() {
			defer workers.Done()
			<-start
			_, err := store.Follow(ctx, follower, "race-author")
			errs <- err
		}()
		go func() {
			defer workers.Done()
			<-start
			_, err := store.Publish(ctx, "race-author", body, key)
			errs <- err
		}()
	}
	close(start)
	workers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent follow/publish operation: %v", err)
		}
	}
	drainIntegrationFanout(t, ctx, store, 3)
	for i := 0; i < participants; i++ {
		follower := fmt.Sprintf("race-reader-%02d", i)
		feed, err := store.Feed(ctx, follower, 100, "")
		if err != nil || len(feed.Items) != participants {
			t.Fatalf("feed after author follow/publish race for %s has %d rows, want %d: %v", follower, len(feed.Items), participants, err)
		}
		seen := make(map[string]struct{}, participants)
		for _, item := range feed.Items {
			if item.AuthorID != "race-author" {
				t.Fatalf("feed contains unexpected author %q", item.AuthorID)
			}
			seen[item.ContentID] = struct{}{}
		}
		if len(seen) != participants {
			t.Fatalf("feed has %d unique content IDs, want %d", len(seen), participants)
		}
	}
}

// Exercise the actual cursor-bearing SQL path, not just the first-page query.
// A four-placeholder query previously received five arguments through HTTP.
func TestPostgresFeedCursorPagination(t *testing.T) {
	store, ctx := openPostgresIntegrationStore(t)
	registerIntegrationUser(t, ctx, store, "cursor-author")
	expected := make(map[string]bool)
	for i := 0; i < 3; i++ {
		result, err := store.Publish(ctx, "cursor-author", fmt.Sprintf("cursor regression post %d", i), fmt.Sprintf("cursor-key-%d", i))
		if err != nil {
			t.Fatalf("publish cursor fixture: %v", err)
		}
		expected[result.Content.ContentID] = true
	}
	seen := make(map[string]bool)
	cursor := ""
	for page := 0; page < 4; page++ {
		result, err := store.Feed(ctx, "cursor-author", 1, cursor)
		if err != nil {
			t.Fatalf("read real cursor page %d: %v", page, err)
		}
		for _, item := range result.Items {
			if seen[item.ContentID] || !expected[item.ContentID] {
				t.Fatal("cursor returned a duplicate or unexpected item")
			}
			seen[item.ContentID] = true
		}
		if result.NextCursor == nil {
			break
		}
		cursor = *result.NextCursor
	}
	if len(seen) != len(expected) {
		t.Fatalf("cursor returned %d items, want %d", len(seen), len(expected))
	}
}

func TestPostgresMigrationRefusesUnownedNonemptySchema(t *testing.T) {
	dsn := os.Getenv("CONTENTPLATFORM_GO_TEST_DSN")
	if strings.TrimSpace(dsn) == "" {
		t.Skip("set CONTENTPLATFORM_GO_TEST_DSN to run isolated PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	suffix, err := randomHex(10)
	if err != nil {
		t.Fatalf("generate isolated test schema name: %v", err)
	}
	schema := "sf_go_foreign_" + suffix
	store, err := Open(ctx, dsn, schema)
	if err != nil {
		t.Fatalf("open empty migration-safety fixture: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_, _ = store.db.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+quoteIdentifier(schema)+" CASCADE")
		_ = store.Close()
	})
	if _, err := store.db.ExecContext(ctx, "CREATE SCHEMA "+quoteIdentifier(schema)); err != nil {
		t.Fatalf("create alien schema fixture: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, "CREATE TABLE "+quoteIdentifier(schema)+`.legacy_users(user_id VARCHAR(100) PRIMARY KEY)`); err != nil {
		t.Fatalf("create alien table fixture: %v", err)
	}
	if err := store.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "ownership marker") {
		t.Fatalf("migration error = %v, want refusal without ownership marker", err)
	}
	var marker bool
	if err := store.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2
		)`, schema, schemaMarkerTable).Scan(&marker); err != nil {
		t.Fatalf("check migration ownership marker: %v", err)
	}
	if marker {
		t.Fatal("refused migration created an ownership marker in an alien schema")
	}
	if _, err := Open(ctx, dsn, schema); err == nil {
		t.Fatal("Open accepted an existing non-empty schema without the Go marker")
	}
}
