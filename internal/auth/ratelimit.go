package auth

import (
	"container/list"
	"math"
	"sync"
	"time"
)

// Default login rate-limiter bounds. The tight limit applies per (IP, email)
// pair. The email-wide limit is loose enough that a single IP, held to its own
// limit, cannot exhaust it and lock the owner out.
const (
	DefaultLoginLimiterCapacity = 4096
	DefaultIPBurst              = 10
	DefaultIPRefill             = 6 * time.Second
	DefaultPairBurst            = 5
	DefaultPairRefill           = 12 * time.Second
	DefaultEmailBurst           = 50
	DefaultEmailRefill          = 2 * time.Second

	// DefaultAttemptLimiterCapacity, DefaultAttemptBurst, and DefaultAttemptRefill
	// configure the per-owner failed-attempt limiter for lamp pairing.
	DefaultAttemptLimiterCapacity = 4096
	DefaultAttemptBurst           = 10
	DefaultAttemptRefill          = 30 * time.Second
)

// LoginLimiterConfig configures LoginLimiter. Zero values use defaults.
type LoginLimiterConfig struct {
	MaxEntries  int
	IPBurst     int
	IPRefill    time.Duration
	PairBurst   int
	PairRefill  time.Duration
	EmailBurst  int
	EmailRefill time.Duration
	Now         func() time.Time
}

// LoginLimiter applies bounded-memory token buckets per IP, per (IP, email)
// pair, and per email to protect the Argon2id login endpoint from brute-force
// and CPU exhaustion.
type LoginLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	ipLRU   *bucketLRU
	pairLRU *bucketLRU
	mailLRU *bucketLRU
}

// NewLoginLimiter constructs a LoginLimiter with bounded LRU state.
func NewLoginLimiter(cfg LoginLimiterConfig) *LoginLimiter {
	maxEntries := positiveOr(cfg.MaxEntries, DefaultLoginLimiterCapacity)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &LoginLimiter{
		now: nowFn,
		ipLRU: newBucketLRU(maxEntries,
			float64(positiveOr(cfg.IPBurst, DefaultIPBurst)), positiveOr(cfg.IPRefill, DefaultIPRefill)),
		pairLRU: newBucketLRU(maxEntries,
			float64(positiveOr(cfg.PairBurst, DefaultPairBurst)), positiveOr(cfg.PairRefill, DefaultPairRefill)),
		mailLRU: newBucketLRU(maxEntries,
			float64(positiveOr(cfg.EmailBurst, DefaultEmailBurst)), positiveOr(cfg.EmailRefill, DefaultEmailRefill)),
	}
}

func positiveOr[T int | time.Duration](v, fallback T) T {
	if v <= 0 {
		return fallback
	}
	return v
}

// Allow reports whether a login attempt from ip for email is permitted.
// When denied, retryAfter is the minimum duration until a token refills.
//
// email must be normalized, or empty when it is not a valid address. The IP is
// checked first and charged for every attempt that reaches the email buckets,
// so an already limited IP can neither create nor evict them.
func (l *LoginLimiter) Allow(ip, email string) (allowed bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if ip != "" {
		b := l.ipLRU.getOrCreate(ip, now)
		if wait := l.ipLRU.wait(b); wait > 0 {
			return false, wait
		}
		b.tokens--
	}
	if email == "" {
		return true, 0
	}

	pair := l.pairLRU.getOrCreate(ip+"|"+email, now)
	if wait := l.pairLRU.wait(pair); wait > 0 {
		return false, wait
	}
	mail := l.mailLRU.getOrCreate(email, now)
	if wait := l.mailLRU.wait(mail); wait > 0 {
		return false, wait
	}
	pair.tokens--
	mail.tokens--
	return true, 0
}

type tokenBucket struct {
	key        string
	tokens     float64
	lastRefill time.Time
}

func (b *tokenBucket) refill(now time.Time, burst float64, interval time.Duration) {
	elapsed := now.Sub(b.lastRefill)
	if elapsed <= 0 {
		return
	}
	added := float64(elapsed) / float64(interval)
	b.tokens = math.Min(burst, b.tokens+added)
	b.lastRefill = now
}

func (b *tokenBucket) timeUntilToken(interval time.Duration) time.Duration {
	missing := 1.0 - b.tokens
	if missing <= 0 {
		return 0
	}
	d := time.Duration(math.Ceil(missing * float64(interval)))
	if d < time.Second {
		return time.Second
	}
	return d
}

type bucketLRU struct {
	capacity       int
	burst          float64
	refillInterval time.Duration
	entries        map[string]*list.Element
	order          *list.List
}

func newBucketLRU(capacity int, burst float64, interval time.Duration) *bucketLRU {
	return &bucketLRU{
		capacity:       capacity,
		burst:          burst,
		refillInterval: interval,
		entries:        make(map[string]*list.Element),
		order:          list.New(),
	}
}

// wait returns how long until b has a token, or 0 when it has one now.
func (c *bucketLRU) wait(b *tokenBucket) time.Duration {
	return b.timeUntilToken(c.refillInterval)
}

// getOrCreate returns the bucket for key, refilled up to now.
func (c *bucketLRU) getOrCreate(key string, now time.Time) *tokenBucket {
	if elem, ok := c.entries[key]; ok {
		c.order.MoveToFront(elem)
		b := elem.Value.(*tokenBucket)
		b.refill(now, c.burst, c.refillInterval)
		return b
	}
	if c.order.Len() >= c.capacity {
		oldest := c.order.Back()
		if oldest != nil {
			c.order.Remove(oldest)
			delete(c.entries, oldest.Value.(*tokenBucket).key)
		}
	}
	b := &tokenBucket{
		key:        key,
		tokens:     c.burst,
		lastRefill: now,
	}
	elem := c.order.PushFront(b)
	c.entries[key] = elem
	return b
}

// AttemptLimiterConfig configures AttemptLimiter. Zero values use defaults.
type AttemptLimiterConfig struct {
	MaxEntries int
	Burst      int
	Refill     time.Duration
	Now        func() time.Time
}

// AttemptLimiter applies a single-key token bucket with reserve-then-refund
// semantics so parallel requests cannot exceed the burst while successful or
// non-guessing outcomes return their reserved token.
type AttemptLimiter struct {
	mu  sync.Mutex
	now func() time.Time
	lru *bucketLRU
}

// NewAttemptLimiter constructs an AttemptLimiter with bounded LRU state.
func NewAttemptLimiter(cfg AttemptLimiterConfig) *AttemptLimiter {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &AttemptLimiter{
		now: nowFn,
		lru: newBucketLRU(
			positiveOr(cfg.MaxEntries, DefaultAttemptLimiterCapacity),
			float64(positiveOr(cfg.Burst, DefaultAttemptBurst)),
			positiveOr(cfg.Refill, DefaultAttemptRefill),
		),
	}
}

// Reserve attempts to take one token for key before performing a lookup.
// When denied, retryAfter is the minimum duration until a token refills.
func (l *AttemptLimiter) Reserve(key string) (allowed bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b := l.lru.getOrCreate(key, now)
	if wait := l.lru.wait(b); wait > 0 {
		return false, wait
	}
	b.tokens--
	return true, 0
}

// Refund returns one previously reserved token for key, capped at the burst.
// If key is absent (for example, evicted while a request was in flight), Refund
// is a no-op so it never inserts a new bucket or evicts another active key.
func (l *AttemptLimiter) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	elem, ok := l.lru.entries[key]
	if !ok {
		return
	}
	b := elem.Value.(*tokenBucket)
	b.refill(l.now(), l.lru.burst, l.lru.refillInterval)
	b.tokens = math.Min(l.lru.burst, b.tokens+1)
}
