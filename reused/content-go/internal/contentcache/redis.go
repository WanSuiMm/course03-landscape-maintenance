// Package contentcache implements the optional, best-effort public-content cache.
package contentcache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/redis/go-redis/v9"
	"searchforge.local/content-go/internal/platform"
)

const (
	cachePrefix      = "sf-go:public-content:v1:"
	indexKey         = "sf-go:public-content:v1:index"
	maxCachedPayload = 128 << 10
)

// PublicContentCache is intentionally narrow: only the already-authorized
// public detail route uses it. Projection reads, search, and private Feed data
// continue to come directly from PostgreSQL.
type PublicContentCache interface {
	GetPublicContent(context.Context, string) (platform.Content, bool)
	PutPublicContent(context.Context, platform.Content)
	InvalidatePublicContent(context.Context, string)
}

type Config struct {
	URL        string
	Timeout    time.Duration
	TTL        time.Duration
	MaxEntries int
}

type Redis struct {
	client     *redis.Client
	timeout    time.Duration
	ttl        time.Duration
	maxEntries int
}

type entry struct {
	Visibility string          `json:"visibility"`
	Content    platform.Content `json:"content"`
}

// NewRedis parses the optional Redis URL but does not require Redis to be up.
// Redis connectivity failures are handled as cache misses by the operations
// below, leaving PostgreSQL as the source of truth.
func NewRedis(cfg Config) (*Redis, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, nil
	}
	if cfg.Timeout < 10*time.Millisecond || cfg.Timeout > 5*time.Second ||
		cfg.TTL < time.Second || cfg.TTL > 5*time.Minute || cfg.MaxEntries < 1 || cfg.MaxEntries > 10000 {
		return nil, errors.New("public content cache configuration is invalid")
	}
	opts, err := redis.ParseURL(cfg.URL)
	if err != nil {
		// ParseURL errors can include URL details. Do not return them to logs.
		return nil, errors.New("SF_GO_REDIS_URL is invalid")
	}
	opts.PoolSize = 8
	opts.MinIdleConns = 0
	opts.MaxRetries = -1
	opts.DialTimeout = cfg.Timeout
	opts.ReadTimeout = cfg.Timeout
	opts.WriteTimeout = cfg.Timeout
	opts.PoolTimeout = cfg.Timeout
	return &Redis{
		client:     redis.NewClient(opts),
		timeout:    cfg.Timeout,
		ttl:        cfg.TTL,
		maxEntries: cfg.MaxEntries,
	}, nil
}

func (c *Redis) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}

func (c *Redis) GetPublicContent(ctx context.Context, contentID string) (platform.Content, bool) {
	if c == nil || c.client == nil || contentID == "" {
		return platform.Content{}, false
	}
	cacheCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	value, err := getAndTouchScript.Run(cacheCtx, c.client, []string{contentKey(contentID), indexKey}, time.Now().UnixMilli(), indexTTL(c.ttl).Milliseconds()).Bytes()
	if err != nil || len(value) == 0 || len(value) > maxCachedPayload {
		return platform.Content{}, false
	}
	var cached entry
	if sonic.ConfigStd.Unmarshal(value, &cached) != nil || cached.Visibility != "public" ||
		cached.Content.ContentID != contentID || cached.Content.Body == "" {
		c.InvalidatePublicContent(ctx, contentID)
		return platform.Content{}, false
	}
	return cached.Content, true
}

func (c *Redis) PutPublicContent(ctx context.Context, content platform.Content) {
	if c == nil || c.client == nil || content.ContentID == "" || content.Body == "" {
		return
	}
	payload, err := sonic.ConfigStd.Marshal(entry{Visibility: "public", Content: content})
	if err != nil || len(payload) > maxCachedPayload {
		return
	}
	cacheCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	_, _ = putBoundedScript.Run(cacheCtx, c.client, []string{indexKey, contentKey(content.ContentID)},
		payload, time.Now().UnixMilli(), c.ttl.Milliseconds(), c.maxEntries, indexTTL(c.ttl).Milliseconds()).Result()
}

func (c *Redis) InvalidatePublicContent(ctx context.Context, contentID string) {
	if c == nil || c.client == nil || contentID == "" {
		return
	}
	cacheCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	_, _ = invalidateScript.Run(cacheCtx, c.client, []string{contentKey(contentID), indexKey}).Result()
}

func contentKey(contentID string) string {
	digest := sha256.Sum256([]byte(contentID))
	return cachePrefix + hex.EncodeToString(digest[:])
}

func indexTTL(ttl time.Duration) time.Duration {
	// Keep the bounded-key index alive beyond the longest content entry. Every
	// hit refreshes it, so key-expiry churn cannot erase the eviction boundary.
	return ttl + time.Minute
}

var getAndTouchScript = redis.NewScript(`
local value = redis.call('GET', KEYS[1])
if value then
  redis.call('ZADD', KEYS[2], ARGV[1], KEYS[1])
  redis.call('PEXPIRE', KEYS[2], ARGV[2])
end
return value
`)

var putBoundedScript = redis.NewScript(`
redis.call('SET', KEYS[2], ARGV[1], 'PX', ARGV[3])
redis.call('ZADD', KEYS[1], ARGV[2], KEYS[2])
local excess = redis.call('ZCARD', KEYS[1]) - tonumber(ARGV[4])
if excess > 0 then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, excess - 1)
  for _, key in ipairs(oldest) do redis.call('DEL', key) end
  redis.call('ZREMRANGEBYRANK', KEYS[1], 0, excess - 1)
end
redis.call('PEXPIRE', KEYS[1], ARGV[5])
return 1
`)

var invalidateScript = redis.NewScript(`
redis.call('DEL', KEYS[1])
redis.call('ZREM', KEYS[2], KEYS[1])
return 1
`)
