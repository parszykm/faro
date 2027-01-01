// Package device protects the lamp call endpoint from runaway lamps and
// secret guessing without ever blocking a venue's working lamps (S-03).
package device

import (
	"container/list"
	"sync"
	"time"

	"github.com/parszykm/faro/internal/auth"
)

// Default limiter bounds.
const (
	DefaultPerLampBurst  = 10
	DefaultPerLampRefill = 2 * time.Second
	DefaultIPFailBurst   = 15
	DefaultIPFailRefill  = 4 * time.Second
	DefaultMaxEntries    = 4096
)

// LimiterConfig configures Limiter. Values <= 0 use defaults.
type LimiterConfig struct {
	PerLampBurst  int
	PerLampRefill time.Duration
	IPFailBurst   int
	IPFailRefill  time.Duration
	MaxEntries    int
	Now           func() time.Time
}

// Limiter combines a per-lamp limit with a per-IP limit on failed
// authentications. Lamps in one restaurant share a public IP, so secrets that
// were already validated skip the per-IP limit.
//
// The validated cache never authorizes a call: every call is still checked in
// PostgreSQL. That is why its entries need no expiry.
type Limiter struct {
	perLamp *auth.AttemptLimiter
	ipFail  *auth.AttemptLimiter

	mu         sync.Mutex
	maxEntries int
	validated  map[[32]byte]*list.Element
	order      *list.List // of [32]byte, most recently validated first
}

// NewLimiter constructs a Limiter with bounded state.
func NewLimiter(cfg LimiterConfig) *Limiter {
	maxEntries := positiveOr(cfg.MaxEntries, DefaultMaxEntries)
	return &Limiter{
		perLamp: auth.NewAttemptLimiter(auth.AttemptLimiterConfig{
			MaxEntries: maxEntries,
			Burst:      positiveOr(cfg.PerLampBurst, DefaultPerLampBurst),
			Refill:     positiveOr(cfg.PerLampRefill, DefaultPerLampRefill),
			Now:        cfg.Now,
		}),
		ipFail: auth.NewAttemptLimiter(auth.AttemptLimiterConfig{
			MaxEntries: maxEntries,
			Burst:      positiveOr(cfg.IPFailBurst, DefaultIPFailBurst),
			Refill:     positiveOr(cfg.IPFailRefill, DefaultIPFailRefill),
			Now:        cfg.Now,
		}),
		maxEntries: maxEntries,
		validated:  make(map[[32]byte]*list.Element),
		order:      list.New(),
	}
}

// AllowDevice takes one token from the bucket of the presented secret.
func (l *Limiter) AllowDevice(secretHash [32]byte) (allowed bool, retryAfter time.Duration) {
	return l.perLamp.Reserve(string(secretHash[:]))
}

// IsValidated reports whether secretHash recently belonged to a paired lamp.
func (l *Limiter) IsValidated(secretHash [32]byte) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.validated[secretHash]
	return ok
}

// MarkValidated records that secretHash belongs to a paired lamp.
func (l *Limiter) MarkValidated(secretHash [32]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if elem, ok := l.validated[secretHash]; ok {
		l.order.MoveToFront(elem)
		return
	}
	if l.order.Len() >= l.maxEntries {
		delete(l.validated, l.order.Remove(l.order.Back()).([32]byte))
	}
	l.validated[secretHash] = l.order.PushFront(secretHash)
}

// ForgetValidated removes secretHash after it was rejected.
func (l *Limiter) ForgetValidated(secretHash [32]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if elem, ok := l.validated[secretHash]; ok {
		l.order.Remove(elem)
		delete(l.validated, secretHash)
	}
}

// ReserveIPFailure takes one failed-authentication token for ipKey before the
// secret is looked up, so parallel guesses cannot exceed the burst.
func (l *Limiter) ReserveIPFailure(ipKey string) (allowed bool, retryAfter time.Duration) {
	return l.ipFail.Reserve(ipKey)
}

// RefundIPFailure returns a reserved token when the authentication did not
// fail after all.
func (l *Limiter) RefundIPFailure(ipKey string) {
	l.ipFail.Refund(ipKey)
}

func positiveOr[T int | time.Duration](v, fallback T) T {
	if v <= 0 {
		return fallback
	}
	return v
}
