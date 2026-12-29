package auth

import (
	"container/list"
	"math"
	"sync"
	"time"
)

// Default login rate-limiter bounds.
const (
	DefaultLoginLimiterCapacity = 4096
	DefaultIPBurst              = 10
	DefaultIPRefill             = 6 * time.Second
	DefaultEmailBurst           = 5
	DefaultEmailRefill          = 12 * time.Second
)

// LoginLimiterConfig configures LoginLimiter. Zero values use defaults.
type LoginLimiterConfig struct {
	MaxEntries  int
	IPBurst     int
	IPRefill    time.Duration
	EmailBurst  int
	EmailRefill time.Duration
	Now         func() time.Time
}

// LoginLimiter applies bounded-memory per-IP and per-email token buckets to
// protect the Argon2id login endpoint from brute-force and CPU exhaustion.
type LoginLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	ipLRU   *bucketLRU
	mailLRU *bucketLRU
}

// NewLoginLimiter constructs a LoginLimiter with bounded LRU state.
func NewLoginLimiter(cfg LoginLimiterConfig) *LoginLimiter {
	maxEntries := cfg.MaxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultLoginLimiterCapacity
	}
	ipBurst := cfg.IPBurst
	if ipBurst <= 0 {
		ipBurst = DefaultIPBurst
	}
	ipRefill := cfg.IPRefill
	if ipRefill <= 0 {
		ipRefill = DefaultIPRefill
	}
	emailBurst := cfg.EmailBurst
	if emailBurst <= 0 {
		emailBurst = DefaultEmailBurst
	}
	emailRefill := cfg.EmailRefill
	if emailRefill <= 0 {
		emailRefill = DefaultEmailRefill
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &LoginLimiter{
		now:     nowFn,
		ipLRU:   newBucketLRU(maxEntries, float64(ipBurst), ipRefill),
		mailLRU: newBucketLRU(maxEntries, float64(emailBurst), emailRefill),
	}
}

// Allow reports whether a login attempt from ip for email is permitted.
// When denied, retryAfter is the minimum duration until a token refills.
// Tokens are deducted only when both applicable buckets permit the attempt.
func (l *LoginLimiter) Allow(ip, email string) (allowed bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	var ipBucket, emailBucket *tokenBucket
	var wait time.Duration

	if ip != "" {
		ipBucket = l.ipLRU.getOrCreate(ip, now)
		ipBucket.refill(now, l.ipLRU.burst, l.ipLRU.refillInterval)
		if ipBucket.tokens < 1.0 {
			wait = maxDuration(wait, ipBucket.timeUntilToken(l.ipLRU.refillInterval))
		}
	}
	if email != "" {
		emailBucket = l.mailLRU.getOrCreate(email, now)
		emailBucket.refill(now, l.mailLRU.burst, l.mailLRU.refillInterval)
		if emailBucket.tokens < 1.0 {
			wait = maxDuration(wait, emailBucket.timeUntilToken(l.mailLRU.refillInterval))
		}
	}

	if wait > 0 {
		return false, wait
	}
	if ipBucket != nil {
		ipBucket.tokens -= 1.0
	}
	if emailBucket != nil {
		emailBucket.tokens -= 1.0
	}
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

func (c *bucketLRU) getOrCreate(key string, now time.Time) *tokenBucket {
	if elem, ok := c.entries[key]; ok {
		c.order.MoveToFront(elem)
		return elem.Value.(*tokenBucket)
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

func maxDuration(a, b time.Duration) time.Duration {
	if b > a {
		return b
	}
	return a
}
