// Package httpapi implements the ContentPlatform JSON API over net/http.
package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/bytedance/sonic"
	"searchforge.local/content-go/internal/platform"
)

const maxRequestBodyBytes = 64 << 10

// Config bounds request processing and configures the independent projection
// credential. Zero-valued fields use conservative service defaults.
type Config struct {
	RequestTimeout     time.Duration
	MaxConcurrent      int
	ProjectionToken    string
	ProjectionConsumer string
	AuthBurst          int
	AuthRatePerSecond  float64
	ContentCache       PublicContentCache
}

// PublicContentCache is consulted only after user-session authentication on
// the public content-detail route. Search, Feed, and projection reads bypass it.
type PublicContentCache interface {
	GetPublicContent(context.Context, string) (platform.Content, bool)
	PutPublicContent(context.Context, platform.Content)
	InvalidatePublicContent(context.Context, string)
}

// NewServer returns an HTTP handler for the business and projection APIs.
// Persistence is provided by the injected repository; the handler never
// constructs a fake or local-only store.
func NewServer(repo platform.APIRepository, cfg Config) http.Handler {
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 10 * time.Second
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 32
	}
	if cfg.ProjectionConsumer == "" {
		cfg.ProjectionConsumer = "searchforge-content-v1"
	}
	if cfg.AuthBurst <= 0 {
		cfg.AuthBurst = 120
	}
	if cfg.AuthRatePerSecond <= 0 {
		cfg.AuthRatePerSecond = 60
	}
	return &server{
		repo:        repo,
		cfg:         cfg,
		contentCache: cfg.ContentCache,
		semaphore:   make(chan struct{}, cfg.MaxConcurrent),
		authLimiter: newAuthLimiter(cfg.AuthBurst, cfg.AuthRatePerSecond, 4096),
	}
}

type server struct {
	repo         platform.APIRepository
	cfg          Config
	contentCache PublicContentCache
	semaphore    chan struct{}
	authLimiter  *authLimiter
	requests    atomic.Uint64
	errors      atomic.Uint64
	rateLimited atomic.Uint64
	overloaded  atomic.Uint64
	inFlight    atomic.Int64
}

type route struct {
	name  string
	allow string
	param string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	recorder := &statusRecorder{ResponseWriter: w}
	recorder.Header().Set("X-Content-Type-Options", "nosniff")
	recorder.Header().Set("Cache-Control", "no-store")
	defer func() {
		if recovered := recover(); recovered != nil {
			if recorder.status == 0 {
				s.writeError(recorder, http.StatusInternalServerError, "internal_error", "request could not be completed")
			}
		}
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 400 {
			s.errors.Add(1)
		}
	}()

	if r.URL == nil {
		s.writeInvalid(recorder, "request target was not accepted")
		return
	}
	matched, ok := matchRoute(r.URL.Path)
	if !ok {
		s.writeError(recorder, http.StatusNotFound, "not_found", "route was not found")
		return
	}
	if r.Method != matched.allow {
		recorder.Header().Set("Allow", matched.allow)
		s.writeError(recorder, http.StatusMethodNotAllowed, "method_not_allowed", "HTTP method is not supported")
		return
	}
	if matched.name == "health" || matched.name == "metrics" {
		s.dispatch(recorder, r, matched)
		return
	}

	select {
	case s.semaphore <- struct{}{}:
		s.inFlight.Add(1)
		defer func() {
			<-s.semaphore
			s.inFlight.Add(-1)
		}()
	default:
		s.overloaded.Add(1)
		s.writeError(recorder, http.StatusServiceUnavailable, "service_busy", "service is temporarily busy")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	s.dispatch(recorder, r, matched)
}

func (s *server) dispatch(w http.ResponseWriter, r *http.Request, matched route) {
	if matched.name == "health" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if matched.name == "metrics" {
		writeJSON(w, http.StatusOK, map[string]uint64{
			"requests_total":        s.requests.Load(),
			"error_responses_total": s.errors.Load(),
			"rate_limited_total":    s.rateLimited.Load(),
			"overloaded_total":      s.overloaded.Load(),
			"in_flight":             uint64(max(s.inFlight.Load(), 0)),
		})
		return
	}
	if matched.name == "ready" {
		if s.repo == nil {
			s.writeError(w, http.StatusServiceUnavailable, "storage_unavailable", "storage is temporarily unavailable")
			return
		}
		if err := s.repo.Ping(r.Context()); err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		return
	}

	if s.repo == nil {
		s.writeError(w, http.StatusServiceUnavailable, "storage_unavailable", "storage is temporarily unavailable")
		return
	}

	switch matched.name {
	case "register":
		if !s.noQuery(w, r) {
			return
		}
		if !s.allowAuth(w, r) {
			return
		}
		var body registerRequest
		if !s.decodeRequest(w, r, []string{"user_id", "display_name", "password"}, &body) {
			return
		}
		if !validNonBlank(body.UserID, 1, 100) || !validNonBlank(body.DisplayName, 1, 200) || !validLength(body.Password, 12, 256) {
			s.writeInvalid(w, "user_id, display_name, or password is invalid")
			return
		}
		response, err := s.repo.Register(r.Context(), body.UserID, body.DisplayName, body.Password)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, response)
	case "login":
		if !s.noQuery(w, r) {
			return
		}
		if !s.allowAuth(w, r) {
			return
		}
		var body loginRequest
		if !s.decodeRequest(w, r, []string{"user_id", "password"}, &body) {
			return
		}
		if !validNonBlank(body.UserID, 1, 100) || !validLength(body.Password, 12, 256) {
			s.writeInvalid(w, "user_id or password is invalid")
			return
		}
		response, err := s.repo.Login(r.Context(), body.UserID, body.Password)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, response)
	case "revoke":
		token, ok := s.requireBearer(w, r)
		if !ok || !s.requireEmptyBody(w, r) || !s.noQuery(w, r) {
			return
		}
		if _, err := s.repo.Authenticate(r.Context(), token); err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		if err := s.repo.Revoke(r.Context(), token); err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
	case "me":
		token, ok := s.requireBearer(w, r)
		if !ok {
			return
		}
		if !s.noQuery(w, r) {
			return
		}
		userID, err := s.repo.Authenticate(r.Context(), token)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"user_id": userID})
	case "follow":
		if !s.noQuery(w, r) {
			return
		}
		var body followRequest
		if !s.decodeRequest(w, r, []string{"followee_id"}, &body) {
			return
		}
		if !validNonBlank(body.FolloweeID, 1, 100) {
			s.writeInvalid(w, "followee_id is invalid")
			return
		}
		userID, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		response, err := s.repo.Follow(r.Context(), userID, body.FolloweeID)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, response)
	case "publish":
		if !s.noQuery(w, r) {
			return
		}
		var body publishRequest
		if !s.decodeRequest(w, r, []string{"body"}, &body) {
			return
		}
		if !validNonBlank(body.Body, 1, 20000) {
			s.writeInvalid(w, "body is invalid")
			return
		}
		idempotencyKey, ok := singleHeader(r, "Idempotency-Key")
		if !ok || !validNonBlank(strings.TrimSpace(idempotencyKey), 1, 200) {
			s.writeInvalid(w, "Idempotency-Key is required once")
			return
		}
		userID, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		response, err := s.repo.Publish(r.Context(), userID, body.Body, strings.TrimSpace(idempotencyKey))
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		status := http.StatusCreated
		if response.Replayed {
			status = http.StatusOK
		}
		writeJSON(w, status, response)
	case "content":
		if _, ok := s.authenticate(w, r); !ok {
			return
		}
		if !s.noQuery(w, r) {
			return
		}
		if !validPathID(matched.param) {
			s.writeInvalid(w, "content_id is invalid")
			return
		}
		response, cached := platform.Content{}, false
		if s.contentCache != nil {
			response, cached = s.contentCache.GetPublicContent(r.Context(), matched.param)
		}
		if !cached {
			var err error
			response, err = s.repo.Content(r.Context(), matched.param)
			if err != nil {
				s.writeRepositoryError(w, err)
				return
			}
			if s.contentCache != nil {
				s.contentCache.PutPublicContent(r.Context(), response)
			}
		}
		writeJSON(w, http.StatusOK, publicContentOf(response))
	case "feed":
		userID, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		query, ok := s.query(w, r, "limit", "cursor")
		if !ok {
			return
		}
		limit, ok := queryLimit(w, query, 20, 100)
		if !ok {
			return
		}
		cursor := query.Get("cursor")
		if len(cursor) > 4096 {
			s.writeInvalid(w, "cursor is too long")
			return
		}
		response, err := s.repo.Feed(r.Context(), userID, limit, cursor)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		if response.Items == nil {
			response.Items = []platform.Content{}
		}
		writeJSON(w, http.StatusOK, response)
	case "search":
		if _, ok := s.authenticate(w, r); !ok {
			return
		}
		query, ok := s.query(w, r, "q", "limit")
		if !ok {
			return
		}
		searchQuery := query.Get("q")
		if !validNonBlank(searchQuery, 1, 200) {
			s.writeInvalid(w, "q is required and must contain at most 200 characters")
			return
		}
		limit, ok := queryLimit(w, query, 20, 100)
		if !ok {
			return
		}
		items, err := s.repo.Search(r.Context(), searchQuery, limit)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		documents := make([]publicContent, 0, len(items))
		for _, item := range items {
			documents = append(documents, publicContentOf(item))
		}
		writeJSON(w, http.StatusOK, map[string][]publicContent{"items": documents})
	case "like":
		if !s.noQuery(w, r) || !s.requireEmptyBody(w, r) {
			return
		}
		if !validPathID(matched.param) {
			s.writeInvalid(w, "content_id is invalid")
			return
		}
		userID, ok := s.authenticate(w, r)
		if !ok {
			return
		}
		response, err := s.repo.Like(r.Context(), userID, matched.param)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		if s.contentCache != nil {
			s.contentCache.InvalidatePublicContent(r.Context(), matched.param)
		}
		writeJSON(w, http.StatusOK, response)
	case "projection_events":
		if !s.authorizeProjection(w, r) {
			return
		}
		query, ok := s.query(w, r, "consumer_id", "limit")
		if !ok {
			return
		}
		consumer, exists := query["consumer_id"]
		if !exists || !validNonBlank(consumer[0], 1, 200) {
			s.writeInvalid(w, "consumer_id is required")
			return
		}
		if !s.requireProjectionConsumer(w, consumer[0]) {
			return
		}
		limit, ok := queryLimit(w, query, 100, 100)
		if !ok {
			return
		}
		events, err := s.repo.PendingProjections(r.Context(), consumer[0], limit)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		if events == nil {
			events = []platform.ProjectionEvent{}
		}
		writeJSON(w, http.StatusOK, map[string][]platform.ProjectionEvent{"events": events})
	case "projection_ack":
		if !s.authorizeProjection(w, r) || !s.noQuery(w, r) {
			return
		}
		var body projectionAckRequest
		if !s.decodeRequest(w, r, []string{"consumer_id", "event_id"}, &body) {
			return
		}
		if !validNonBlank(body.ConsumerID, 1, 200) || !validNonBlank(body.EventID, 1, 200) {
			s.writeInvalid(w, "consumer_id and event_id are required")
			return
		}
		if !s.requireProjectionConsumer(w, body.ConsumerID) {
			return
		}
		err := s.repo.AckProjection(r.Context(), body.ConsumerID, body.EventID)
		if errors.Is(err, platform.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]bool{"acknowledged": false})
			return
		}
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"acknowledged": true})
	case "projection_content":
		if !s.authorizeProjection(w, r) || !s.noQuery(w, r) {
			return
		}
		if !validPathID(matched.param) {
			s.writeInvalid(w, "content_id is invalid")
			return
		}
		document, err := s.repo.Content(r.Context(), matched.param)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, publicContentOf(document).SourceDocument)
	case "projection_resolve":
		if !s.authorizeProjection(w, r) || !s.noQuery(w, r) {
			return
		}
		var body resolveRequest
		if !s.decodeRequest(w, r, []string{"content_ids"}, &body) {
			return
		}
		if body.ContentIDs == nil || len(body.ContentIDs) > 20 {
			s.writeInvalid(w, "content_ids must be an array containing at most 20 IDs")
			return
		}
		seen := make(map[string]struct{}, len(body.ContentIDs))
		for _, id := range body.ContentIDs {
			if !validPathID(id) {
				s.writeInvalid(w, "content_ids contains an invalid ID")
				return
			}
			if _, exists := seen[id]; exists {
				s.writeInvalid(w, "content_ids must not contain duplicates")
				return
			}
			seen[id] = struct{}{}
		}
		documents, err := s.repo.Resolve(r.Context(), body.ContentIDs)
		if err != nil {
			s.writeRepositoryError(w, err)
			return
		}
		if documents == nil {
			documents = []platform.SourceDocument{}
		}
		writeJSON(w, http.StatusOK, map[string][]platform.SourceDocument{"items": documents})
	default:
		s.writeError(w, http.StatusInternalServerError, "internal_error", "request could not be completed")
	}
}

// A public read is shared by the community and CreatorDesk. Keep the
// community fields alongside the source metadata used to verify a publication.
type publicContent struct {
	platform.SourceDocument
	AuthorName string `json:"author_name"`
	LikeCount  int64  `json:"like_count"`
}

func publicContentOf(content platform.Content) publicContent {
	return publicContent{
		SourceDocument: platform.SourceDocument{
			ContentID:   content.ContentID,
			AuthorID:    content.AuthorID,
			Body:        content.Body,
			PublishedAt: content.PublishedAt,
			Version:     1,
			Visibility:  "public",
			SourceURI:   "/v1/content/" + content.ContentID,
		},
		AuthorName: content.AuthorName,
		LikeCount:  content.LikeCount,
	}
}

type registerRequest struct {
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

type loginRequest struct {
	UserID   string `json:"user_id"`
	Password string `json:"password"`
}

type followRequest struct {
	FolloweeID string `json:"followee_id"`
}

type publishRequest struct {
	Body string `json:"body"`
}

type projectionAckRequest struct {
	ConsumerID string `json:"consumer_id"`
	EventID    string `json:"event_id"`
}

type resolveRequest struct {
	ContentIDs []string `json:"content_ids"`
}

func matchRoute(path string) (route, bool) {
	static := map[string]route{
		"/healthz":                               {name: "health", allow: http.MethodGet},
		"/readyz":                                {name: "ready", allow: http.MethodGet},
		"/metrics":                               {name: "metrics", allow: http.MethodGet},
		"/v1/users":                              {name: "register", allow: http.MethodPost},
		"/v1/sessions":                           {name: "login", allow: http.MethodPost},
		"/v1/sessions/current":                   {name: "revoke", allow: http.MethodDelete},
		"/v1/me":                                 {name: "me", allow: http.MethodGet},
		"/v1/follows":                            {name: "follow", allow: http.MethodPost},
		"/v1/content":                            {name: "publish", allow: http.MethodPost},
		"/v1/feed":                               {name: "feed", allow: http.MethodGet},
		"/v1/search":                             {name: "search", allow: http.MethodGet},
		"/internal/v1/content-projection/events": {name: "projection_events", allow: http.MethodGet},
		"/internal/v1/content-projection/ack":    {name: "projection_ack", allow: http.MethodPost},
		"/internal/v1/content-projection/resolve": {name: "projection_resolve", allow: http.MethodPost},
	}
	if found, ok := static[path]; ok {
		return found, true
	}
	parts := strings.Split(path, "/")
	if len(parts) == 4 && parts[1] == "v1" && parts[2] == "content" && validRouteSegment(parts[3]) {
		return route{name: "content", allow: http.MethodGet, param: parts[3]}, true
	}
	if len(parts) == 5 && parts[1] == "v1" && parts[2] == "content" && validRouteSegment(parts[3]) && parts[4] == "likes" {
		return route{name: "like", allow: http.MethodPost, param: parts[3]}, true
	}
	if len(parts) == 6 && parts[1] == "internal" && parts[2] == "v1" && parts[3] == "content-projection" && parts[4] == "content" && validRouteSegment(parts[5]) {
		return route{name: "projection_content", allow: http.MethodGet, param: parts[5]}, true
	}
	return route{}, false
}

func validRouteSegment(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, "/\\")
}

func (s *server) allowAuth(w http.ResponseWriter, r *http.Request) bool {
	if s.authLimiter.Allow(peerIP(r.RemoteAddr)) {
		return true
	}
	s.rateLimited.Add(1)
	s.writeError(w, http.StatusTooManyRequests, "rate_limited", "request rate is temporarily limited")
	return false
}

func (s *server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	token, ok := s.requireBearer(w, r)
	if !ok {
		return "", false
	}
	userID, err := s.repo.Authenticate(r.Context(), token)
	if err != nil {
		s.writeRepositoryError(w, err)
		return "", false
	}
	return userID, true
}

func (s *server) requireBearer(w http.ResponseWriter, r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		s.writeError(w, http.StatusUnauthorized, "authentication_required", "credentials were not accepted")
		return "", false
	}
	scheme, token, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" || token != strings.TrimSpace(token) || hasSpace(token) {
		s.writeError(w, http.StatusUnauthorized, "authentication_required", "credentials were not accepted")
		return "", false
	}
	return token, true
}

func (s *server) authorizeProjection(w http.ResponseWriter, r *http.Request) bool {
	if s.cfg.ProjectionToken == "" {
		s.writeError(w, http.StatusNotFound, "not_found", "route was not found")
		return false
	}
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		s.writeError(w, http.StatusUnauthorized, "authentication_required", "credentials were not accepted")
		return false
	}
	scheme, token, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || token == "" || token != strings.TrimSpace(token) || hasSpace(token) {
		s.writeError(w, http.StatusUnauthorized, "authentication_required", "credentials were not accepted")
		return false
	}
	expectedDigest := sha256.Sum256([]byte(s.cfg.ProjectionToken))
	suppliedDigest := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(expectedDigest[:], suppliedDigest[:]) != 1 {
		s.writeError(w, http.StatusUnauthorized, "authentication_required", "credentials were not accepted")
		return false
	}
	return true
}

func (s *server) requireProjectionConsumer(w http.ResponseWriter, consumer string) bool {
	if consumer != s.cfg.ProjectionConsumer {
		s.writeError(w, http.StatusForbidden, "forbidden", "consumer is not enabled for this source")
		return false
	}
	return true
}

func (s *server) query(w http.ResponseWriter, r *http.Request, allowed ...string) (url.Values, bool) {
	if len(r.URL.RawQuery) > 4096 {
		s.writeInvalid(w, "query string is too long")
		return nil, false
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		s.writeInvalid(w, "query string was not accepted")
		return nil, false
	}
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = struct{}{}
	}
	valueCount := 0
	for key, items := range values {
		if _, ok := allowedSet[key]; !ok || len(items) != 1 {
			s.writeInvalid(w, "unsupported or repeated query parameter")
			return nil, false
		}
		valueCount += len(items)
	}
	if valueCount > len(allowed) {
		s.writeInvalid(w, "too many query parameters")
		return nil, false
	}
	return values, true
}

func (s *server) noQuery(w http.ResponseWriter, r *http.Request) bool {
	_, ok := s.query(w, r)
	return ok
}

func queryLimit(w http.ResponseWriter, query url.Values, fallback, maximum int) (int, bool) {
	raw, exists := query["limit"]
	if !exists {
		return fallback, true
	}
	value, err := strconv.Atoi(raw[0])
	if err != nil {
		writeInvalidResponse(w, "limit must be an integer")
		return 0, false
	}
	if value < 1 || value > maximum {
		writeInvalidResponse(w, fmt.Sprintf("limit must be from 1 to %d", maximum))
		return 0, false
	}
	return value, true
}

func (s *server) requireEmptyBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
		s.writeInvalid(w, "request body must be empty")
		return false
	}
	if r.Body == nil {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1))
	if err != nil || len(body) > 0 {
		s.writeInvalid(w, "request body must be empty")
		return false
	}
	return true
}

func (s *server) decodeRequest(w http.ResponseWriter, r *http.Request, fields []string, out any) bool {
	if len(r.Header.Values("Content-Type")) != 1 {
		s.writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "application/json is required")
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		s.writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "application/json is required")
		return false
	}
	if r.ContentLength > maxRequestBodyBytes {
		s.writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds 64 KiB")
		return false
	}
	if r.Body == nil {
		s.writeInvalid(w, "request body must be a JSON object")
		return false
	}
	body, err := readBoundedBody(w, r)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			s.writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body exceeds 64 KiB")
		} else {
			s.writeError(w, http.StatusBadRequest, "invalid_json", "request body was not accepted")
		}
		return false
	}
	if !decodeStrictObject(body, fields, out) {
		s.writeError(w, http.StatusBadRequest, "invalid_request", "request fields do not match the route contract")
		return false
	}
	return true
}

func (s *server) writeInvalid(w http.ResponseWriter, message string) {
	s.writeError(w, http.StatusBadRequest, "invalid_request", message)
}

func (s *server) writeRepositoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, platform.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, "invalid_request", "request was not accepted")
	case errors.Is(err, platform.ErrUnauthorized):
		s.writeError(w, http.StatusUnauthorized, "authentication_required", "credentials were not accepted")
	case errors.Is(err, platform.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "not_found", "resource was not found")
	case errors.Is(err, platform.ErrConflict):
		s.writeError(w, http.StatusConflict, "conflict", "request conflicts with stored data")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		s.writeError(w, http.StatusServiceUnavailable, "request_timeout", "request could not complete before its deadline")
	default:
		// Persistence errors may wrap a driver error containing the DSN. Keep the
		// response generic and do not log the underlying error.
		s.writeError(w, http.StatusServiceUnavailable, "storage_unavailable", "storage is temporarily unavailable")
	}
}

func (s *server) writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func writeInvalidResponse(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "message": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	body, err := sonic.ConfigStd.Marshal(value)
	if err != nil {
		return
	}
	_, _ = w.Write(append(body, '\n'))
}

func validNonBlank(value string, minimum, maximum int) bool {
	return strings.TrimSpace(value) != "" && validLength(value, minimum, maximum)
}

func validLength(value string, minimum, maximum int) bool {
	count := 0
	for range value {
		count++
	}
	return count >= minimum && count <= maximum
}

func validPathID(value string) bool {
	if !validNonBlank(value, 1, 200) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) || unicode.IsSpace(character) || character == '/' || character == '\\' {
			return false
		}
	}
	return true
}

func hasSpace(value string) bool {
	for _, character := range value {
		if unicode.IsSpace(character) {
			return true
		}
	}
	return false
}

func peerIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return host
	}
	return strings.Trim(remoteAddr, "[]")
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}
