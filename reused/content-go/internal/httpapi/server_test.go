package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"searchforge.local/content-go/internal/platform"
)

type fakeRepository struct {
	registered bool
	published  bool
	pinged     bool
	searchHits []platform.Content
}

func (f *fakeRepository) Register(_ context.Context, userID, displayName, _ string) (platform.Session, error) {
	f.registered = true
	return platform.Session{UserID: userID, AccessToken: "session-token", TokenType: "Bearer", ExpiresAt: 1000}, nil
}

func (f *fakeRepository) Login(_ context.Context, userID, _ string) (platform.Session, error) {
	return platform.Session{UserID: userID, AccessToken: "session-token", TokenType: "Bearer", ExpiresAt: 1000}, nil
}

func (f *fakeRepository) Authenticate(_ context.Context, token string) (string, error) {
	if token != "session-token" {
		return "", platform.ErrUnauthorized
	}
	return "alice", nil
}

func (f *fakeRepository) Revoke(context.Context, string) error { return nil }

func (f *fakeRepository) Follow(_ context.Context, follower, followee string) (platform.FollowResult, error) {
	return platform.FollowResult{FollowerID: follower, FolloweeID: followee, Created: true}, nil
}

func (f *fakeRepository) Publish(_ context.Context, author, body, _ string) (platform.PublishResult, error) {
	f.published = true
	return platform.PublishResult{
		Content: platform.Content{ContentID: "post-1", AuthorID: author, AuthorName: "Alice", Body: body, PublishedAt: "2026-11-13T00:00:00Z"},
	}, nil
}

func (f *fakeRepository) Content(_ context.Context, contentID string) (platform.Content, error) {
	return platform.Content{ContentID: contentID, AuthorID: "alice", AuthorName: "Alice", Body: "hello", PublishedAt: "2026-11-13T00:00:00Z"}, nil
}

func (f *fakeRepository) Feed(context.Context, string, int, string) (platform.FeedPage, error) {
	return platform.FeedPage{Items: []platform.Content{}, NextCursor: nil}, nil
}

func (f *fakeRepository) Search(context.Context, string, int) ([]platform.Content, error) {
	return f.searchHits, nil
}

func (f *fakeRepository) Like(context.Context, string, string) (platform.LikeResult, error) {
	return platform.LikeResult{Liked: true, LikeCount: 1}, nil
}

func (f *fakeRepository) PendingProjections(context.Context, string, int) ([]platform.ProjectionEvent, error) {
	return []platform.ProjectionEvent{{
		SchemaVersion: 1, EventID: "event-1", EventType: "content.published", ContentID: "post-1",
		Version: 1, Visibility: "public", AuthorID: "alice", Body: "hello",
		PublishedAt: "2026-11-13T00:00:00Z", OccurredAt: "2026-11-13T00:00:00Z", SourceURI: "/v1/content/post-1",
	}}, nil
}

func (f *fakeRepository) AckProjection(_ context.Context, _, eventID string) error {
	if eventID == "unknown" {
		return platform.ErrNotFound
	}
	return nil
}

func (f *fakeRepository) Resolve(_ context.Context, ids []string) ([]platform.SourceDocument, error) {
	items := make([]platform.SourceDocument, 0, len(ids))
	for _, id := range ids {
		items = append(items, platform.SourceDocument{ContentID: id, AuthorID: "alice", Body: "hello"})
	}
	return items, nil
}

func (f *fakeRepository) Ping(context.Context) error {
	f.pinged = true
	return nil
}

func TestStrictJSONRejectsDuplicateUnknownAndTrailingFields(t *testing.T) {
	repo := &fakeRepository{}
	handler := NewServer(repo, Config{})
	for _, body := range []string{
		`{"user_id":"alice","user_id":"mallory","display_name":"Alice","password":"long-password-123"}`,
		`{"user_id":"alice","display_name":"Alice","password":"long-password-123","extra":true}`,
		`{"user_id":"alice","display_name":"Alice","password":"long-password-123"} {}`,
	} {
		response := request(handler, http.MethodPost, "/v1/users", body, nil)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("POST /v1/users status = %d, want 400 for %s", response.Code, body)
		}
	}
	if repo.registered {
		t.Fatal("invalid JSON reached the repository")
	}
}

func TestRouteMethodAndQueryValidation(t *testing.T) {
	handler := NewServer(&fakeRepository{}, Config{})
	for _, test := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/v1/users", http.StatusMethodNotAllowed},
		{http.MethodGet, "/v1/not-a-route", http.StatusNotFound},
		{http.MethodGet, "/v1/feed?limit=1&limit=2", http.StatusBadRequest},
		{http.MethodGet, "/v1/feed?unknown=x", http.StatusBadRequest},
	} {
		response := requestWithHeaders(handler, test.method, test.path, "", map[string]string{"Authorization": "Bearer session-token"})
		if response.Code != test.want {
			t.Errorf("%s %s status = %d, want %d", test.method, test.path, response.Code, test.want)
		}
	}
}

func TestRegistrationSessionAndAuthenticatedReads(t *testing.T) {
	repo := &fakeRepository{}
	handler := NewServer(repo, Config{})
	registered := request(handler, http.MethodPost, "/v1/users", `{"user_id":"alice","display_name":"Alice","password":"long-password-123"}`, nil)
	var session platform.Session
	if err := json.Unmarshal(registered.Body.Bytes(), &session); err != nil || registered.Code != http.StatusCreated || session.AccessToken != "session-token" {
		t.Fatalf("registration response status=%d body=%s error=%v", registered.Code, registered.Body.String(), err)
	}

	userHeaders := map[string]string{"Authorization": "Bearer session-token"}
	me := requestWithHeaders(handler, http.MethodGet, "/v1/me", "", userHeaders)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"user_id":"alice"`) {
		t.Fatalf("GET /v1/me status=%d body=%s", me.Code, me.Body.String())
	}
	content := requestWithHeaders(handler, http.MethodGet, "/v1/content/post-1", "", userHeaders)
	if content.Code != http.StatusOK || !strings.Contains(content.Body.String(), `"content_id":"post-1"`) {
		t.Fatalf("GET /v1/content/post-1 status=%d body=%s", content.Code, content.Body.String())
	}
}

func TestSearchAndDetailSharePublicPublicationContract(t *testing.T) {
	repo := &fakeRepository{}
	article, err := repo.Content(context.Background(), "post-1")
	if err != nil {
		t.Fatal(err)
	}
	repo.searchHits = []platform.Content{article}
	// The public routes work even with no projection consumer configured.
	handler := NewServer(repo, Config{})
	const searchPath = "/v1/search?q=hello&limit=10"
	const detailPath = "/v1/content/post-1"
	if got := request(handler, http.MethodGet, searchPath, "", nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search status = %d, want 401", got.Code)
	}
	headers := map[string]string{"Authorization": "Bearer session-token"}
	search := requestWithHeaders(handler, http.MethodGet, searchPath, "", headers)
	var listing struct {
		Items []publicContent `json:"items"`
	}
	if err := json.Unmarshal(search.Body.Bytes(), &listing); err != nil || search.Code != http.StatusOK || len(listing.Items) != 1 {
		t.Fatalf("search: status=%d body=%s error=%v", search.Code, search.Body.String(), err)
	}
	detail := requestWithHeaders(handler, http.MethodGet, detailPath, "", headers)
	var readback publicContent
	if err := json.Unmarshal(detail.Body.Bytes(), &readback); err != nil || detail.Code != http.StatusOK {
		t.Fatalf("detail: status=%d body=%s error=%v", detail.Code, detail.Body.String(), err)
	}
	want := publicContent{
		SourceDocument: platform.SourceDocument{
			ContentID: article.ContentID, AuthorID: article.AuthorID, Body: article.Body,
			PublishedAt: article.PublishedAt, Version: 1, Visibility: "public", SourceURI: detailPath,
		},
		AuthorName: article.AuthorName, LikeCount: article.LikeCount,
	}
	if listing.Items[0] != want || readback != want {
		t.Fatalf("search hit %+v and readback %+v, want %+v", listing.Items[0], readback, want)
	}
	repo.searchHits = nil
	empty := requestWithHeaders(handler, http.MethodGet, searchPath, "", headers)
	if empty.Code != http.StatusOK || strings.TrimSpace(empty.Body.String()) != `{"items":[]}` {
		t.Fatalf("empty search: status=%d body=%s", empty.Code, empty.Body.String())
	}
}

func TestPublishAndProjectionWrappers(t *testing.T) {
	repo := &fakeRepository{}
	handler := NewServer(repo, Config{ProjectionToken: strings.Repeat("p", 32)})
	publishHeaders := map[string]string{
		"Authorization":   "Bearer session-token",
		"Idempotency-Key": "publish-1",
	}
	response := requestWithHeaders(handler, http.MethodPost, "/v1/content", `{"body":"hello"}`, publishHeaders)
	if response.Code != http.StatusCreated || !repo.published {
		t.Fatalf("publish status = %d, published=%v", response.Code, repo.published)
	}
	var published platform.PublishResult
	if err := json.Unmarshal(response.Body.Bytes(), &published); err != nil || published.Content.ContentID != "post-1" {
		t.Fatalf("publish response = %s, error = %v", response.Body.String(), err)
	}

	projectionHeaders := map[string]string{"Authorization": "Bearer " + strings.Repeat("p", 32)}
	events := requestWithHeaders(handler, http.MethodGet, "/internal/v1/content-projection/events?consumer_id=searchforge-content-v1", "", projectionHeaders)
	if events.Code != http.StatusOK {
		t.Fatalf("projection events status = %d, body = %s", events.Code, events.Body.String())
	}
	var eventResponse struct {
		Events []platform.ProjectionEvent `json:"events"`
	}
	if err := json.Unmarshal(events.Body.Bytes(), &eventResponse); err != nil || len(eventResponse.Events) != 1 {
		t.Fatalf("projection events response = %s, error = %v", events.Body.String(), err)
	}
	if eventResponse.Events[0].SourceURI != "/v1/content/post-1" {
		t.Fatalf("projection event source_uri = %q", eventResponse.Events[0].SourceURI)
	}

	ack := requestWithHeaders(handler, http.MethodPost, "/internal/v1/content-projection/ack", `{"consumer_id":"searchforge-content-v1","event_id":"unknown"}`, projectionHeaders)
	var ackResponse map[string]bool
	if err := json.Unmarshal(ack.Body.Bytes(), &ackResponse); err != nil || ack.Code != http.StatusOK || ackResponse["acknowledged"] {
		t.Fatalf("unknown projection ack = status %d body %s error %v", ack.Code, ack.Body.String(), err)
	}
}

func TestProjectionDisabledAndReady(t *testing.T) {
	repo := &fakeRepository{}
	handler := NewServer(repo, Config{})
	disabled := request(handler, http.MethodGet, "/internal/v1/content-projection/events?consumer_id=searchforge-content-v1", "", nil)
	if disabled.Code != http.StatusNotFound {
		t.Fatalf("disabled projection status = %d, want 404", disabled.Code)
	}
	ready := request(handler, http.MethodGet, "/readyz", "", nil)
	if ready.Code != http.StatusOK || !repo.pinged {
		t.Fatalf("ready status = %d, pinged=%v", ready.Code, repo.pinged)
	}
}

func TestProjectionContentAndResolveResponseShapes(t *testing.T) {
	token := strings.Repeat("s", 32)
	handler := NewServer(&fakeRepository{}, Config{ProjectionToken: token})
	headers := map[string]string{"Authorization": "Bearer " + token}
	content := requestWithHeaders(handler, http.MethodGet, "/internal/v1/content-projection/content/post-1", "", headers)
	var document platform.SourceDocument
	if err := json.Unmarshal(content.Body.Bytes(), &document); err != nil || content.Code != http.StatusOK || document.SourceURI != "/v1/content/post-1" || document.Version != 1 {
		t.Fatalf("projection content status=%d body=%s error=%v", content.Code, content.Body.String(), err)
	}
	resolved := requestWithHeaders(handler, http.MethodPost, "/internal/v1/content-projection/resolve", `{"content_ids":["post-1"]}`, headers)
	var response struct {
		Items []platform.SourceDocument `json:"items"`
	}
	if err := json.Unmarshal(resolved.Body.Bytes(), &response); err != nil || resolved.Code != http.StatusOK || len(response.Items) != 1 {
		t.Fatalf("projection resolve status=%d body=%s error=%v", resolved.Code, resolved.Body.String(), err)
	}
}

func TestRepositoryErrorMessagesAreSanitized(t *testing.T) {
	repo := &errorRepository{fakeRepository: &fakeRepository{}, err: errors.New("postgres://user:secret@host/db")}
	handler := NewServer(repo, Config{})
	response := requestWithHeaders(handler, http.MethodGet, "/v1/me", "", map[string]string{"Authorization": "Bearer session-token"})
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "secret") || strings.Contains(response.Body.String(), "postgres://") {
		t.Fatalf("storage error response was not safe: status=%d body=%s", response.Code, response.Body.String())
	}
}

type errorRepository struct {
	*fakeRepository
	err error
}

func (f *errorRepository) Authenticate(context.Context, string) (string, error) { return "", f.err }

func request(handler http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	return requestWithHeaders(handler, method, path, body, headers)
}

func requestWithHeaders(handler http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.RemoteAddr = "192.0.2.10:41230"
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
