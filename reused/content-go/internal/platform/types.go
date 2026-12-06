// Package platform defines the persistent business and feed-worker contracts.
package platform

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("not_found")
	ErrUnauthorized = errors.New("unauthorized")
	ErrConflict     = errors.New("conflict")
	ErrInvalid      = errors.New("invalid_request")
	ErrNoJobs       = errors.New("no_jobs")
	ErrLostLease    = errors.New("lost_lease")
)

type Content struct {
	ContentID   string `json:"content_id"`
	AuthorID    string `json:"author_id"`
	AuthorName  string `json:"author_name"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	LikeCount   int64  `json:"like_count"`
}
type Session struct {
	UserID      string  `json:"user_id"`
	AccessToken string  `json:"access_token"`
	TokenType   string  `json:"token_type"`
	ExpiresAt   float64 `json:"expires_at"`
}
type FollowResult struct {
	FollowerID string `json:"follower_id"`
	FolloweeID string `json:"followee_id"`
	Created    bool   `json:"created"`
}
type PublishResult struct {
	Content  Content `json:"content"`
	Replayed bool    `json:"replayed"`
}
type FeedPage struct {
	Items      []Content `json:"items"`
	NextCursor *string   `json:"next_cursor"`
}
type LikeResult struct {
	Liked     bool  `json:"liked"`
	LikeCount int64 `json:"like_count"`
}
type ProjectionEvent struct {
	SchemaVersion int    `json:"schema_version"`
	EventID       string `json:"event_id"`
	EventType     string `json:"event_type"`
	ContentID     string `json:"content_id"`
	Version       int64  `json:"version"`
	Visibility    string `json:"visibility"`
	AuthorID      string `json:"author_id"`
	Body          string `json:"body"`
	PublishedAt   string `json:"published_at"`
	OccurredAt    string `json:"occurred_at"`
	SourceURI     string `json:"source_uri"`
}
type SourceDocument struct {
	ContentID   string `json:"content_id"`
	AuthorID    string `json:"author_id"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Version     int64  `json:"version"`
	Visibility  string `json:"visibility"`
	SourceURI   string `json:"source_uri"`
}

// APIRepository deliberately keeps HTTP and persistence independently testable.
type APIRepository interface {
	Register(context.Context, string, string, string) (Session, error)
	Login(context.Context, string, string) (Session, error)
	Authenticate(context.Context, string) (string, error)
	Revoke(context.Context, string) error
	Follow(context.Context, string, string) (FollowResult, error)
	Publish(context.Context, string, string, string) (PublishResult, error)
	Content(context.Context, string) (Content, error)
	Feed(context.Context, string, int, string) (FeedPage, error)
	Search(context.Context, string, int) ([]Content, error)
	Like(context.Context, string, string) (LikeResult, error)
	PendingProjections(context.Context, string, int) ([]ProjectionEvent, error)
	AckProjection(context.Context, string, string) error
	Resolve(context.Context, []string) ([]SourceDocument, error)
	Ping(context.Context) error
}

type FanoutJob struct {
	ID         string
	Kind       string
	LeaseToken string
	Attempts   int
}
type BatchResult struct {
	Done     bool
	Inserted int64
}

// A claimed job is fenced by LeaseToken. Each batch commits its materialized
// rows and progress cursor atomically; an expired worker cannot advance it.
type FanoutRepository interface {
	ClaimFanout(context.Context, string, time.Duration, int) (FanoutJob, error)
	ProcessFanoutBatch(context.Context, FanoutJob, int, time.Duration) (BatchResult, error)
	FailFanout(context.Context, FanoutJob, string, time.Duration, int) error
}
