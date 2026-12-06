package httpapi

import (
	"sync"
	"time"
)

type authLimiter struct {
	mu       sync.Mutex
	buckets  map[string]tokenBucket
	capacity float64
	rate     float64
	maxPeers int
}

type tokenBucket struct {
	tokens   float64
	updated  time.Time
	lastSeen time.Time
}

func newAuthLimiter(capacity int, rate float64, maxPeers int) *authLimiter {
	if capacity < 1 {
		capacity = 1
	}
	if rate <= 0 {
		rate = 1
	}
	if maxPeers < 1 {
		maxPeers = 1
	}
	return &authLimiter{
		buckets:  make(map[string]tokenBucket),
		capacity: float64(capacity),
		rate:     rate,
		maxPeers: maxPeers,
	}
}

func (l *authLimiter) Allow(peer string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	bucket, exists := l.buckets[peer]
	if !exists {
		if len(l.buckets) >= l.maxPeers {
			l.evictOldest()
		}
		bucket = tokenBucket{tokens: l.capacity, updated: now, lastSeen: now}
	}
	if elapsed := now.Sub(bucket.updated).Seconds(); elapsed > 0 {
		bucket.tokens += elapsed * l.rate
		if bucket.tokens > l.capacity {
			bucket.tokens = l.capacity
		}
	}
	bucket.updated = now
	bucket.lastSeen = now
	if bucket.tokens < 1 {
		l.buckets[peer] = bucket
		return false
	}
	bucket.tokens--
	l.buckets[peer] = bucket
	return true
}

func (l *authLimiter) evictOldest() {
	var oldestPeer string
	var oldestTime time.Time
	first := true
	for peer, bucket := range l.buckets {
		if first || bucket.lastSeen.Before(oldestTime) {
			oldestPeer, oldestTime, first = peer, bucket.lastSeen, false
		}
	}
	if !first {
		delete(l.buckets, oldestPeer)
	}
}
