package device

import (
	"crypto/sha256"
	"fmt"
	"sync"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newClock() *clock { return &clock{t: time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)} }

func hash(i int) [32]byte { return sha256.Sum256(fmt.Appendf(nil, "secret-%d", i)) }

func TestLimiter_PerLampBurstAndRefill(t *testing.T) {
	c := newClock()
	l := NewLimiter(LimiterConfig{Now: c.now})
	for i := range DefaultPerLampBurst {
		if ok, _ := l.AllowDevice(hash(1)); !ok {
			t.Fatalf("press %d denied inside the burst", i+1)
		}
	}
	if ok, retry := l.AllowDevice(hash(1)); ok || retry != DefaultPerLampRefill {
		t.Errorf("press after burst = (%v, %s), want denied for %s", ok, retry, DefaultPerLampRefill)
	}
	if ok, _ := l.AllowDevice(hash(2)); !ok {
		t.Error("another lamp was denied")
	}
	c.t = c.t.Add(DefaultPerLampRefill)
	if ok, _ := l.AllowDevice(hash(1)); !ok {
		t.Error("press after refill denied")
	}
}

// call mirrors the order in which the HTTP handler uses the limiter.
func call(l *Limiter, secret [32]byte, ip string, paired bool) (limited bool) {
	if ok, _ := l.AllowDevice(secret); !ok {
		return true
	}
	cached := l.IsValidated(secret)
	if !cached {
		if ok, _ := l.ReserveIPFailure(ip); !ok {
			return true
		}
	}
	if !paired {
		l.ForgetValidated(secret)
		return false
	}
	l.MarkValidated(secret)
	if !cached {
		l.RefundIPFailure(ip)
	}
	return false
}

func TestLimiter_ValidatedLampsBehindOneIPAreNeverBlocked(t *testing.T) {
	const lamps, ip = 120, "203.0.113.7"
	c := newClock()
	l := NewLimiter(LimiterConfig{Now: c.now})

	// More lamps than the IP burst: successful calls must not use it up.
	for i := range lamps {
		if call(l, hash(i), ip, true) {
			t.Fatalf("first call of lamp %d limited", i)
		}
	}

	c.t = c.t.Add(9 * time.Hour)
	limited := 0
	for i := range 100 {
		if call(l, hash(10_000+i), ip, false) {
			limited++
		}
	}
	if want := 100 - DefaultIPFailBurst; limited != want {
		t.Errorf("limited guesses = %d, want %d", limited, want)
	}
	for i := range lamps {
		if call(l, hash(i), ip, true) {
			t.Fatalf("validated lamp %d limited while its IP is exhausted", i)
		}
	}
	if call(l, hash(10_500), "198.51.100.1", false) {
		t.Error("another IP was limited")
	}

	// A rejected lamp loses the bypass.
	l.ForgetValidated(hash(0))
	if !call(l, hash(0), ip, true) {
		t.Error("forgotten lamp still bypasses the exhausted IP limit")
	}
}

func TestLimiter_ValidatedCacheIsBoundedLRU(t *testing.T) {
	l := NewLimiter(LimiterConfig{MaxEntries: 3})
	for i := range 3 {
		l.MarkValidated(hash(i))
	}
	l.MarkValidated(hash(0)) // now the most recent
	l.MarkValidated(hash(3)) // evicts 1
	for i, want := range []bool{true, false, true, true} {
		if got := l.IsValidated(hash(i)); got != want {
			t.Errorf("IsValidated(%d) = %v, want %v", i, got, want)
		}
	}
	l.ForgetValidated(hash(99)) // unknown: no-op
	if len(l.validated) != 3 || l.order.Len() != 3 {
		t.Errorf("cache size = %d/%d, want 3", len(l.validated), l.order.Len())
	}
}

func TestLimiter_RefundDoesNotInsertEvictedKeys(t *testing.T) {
	c := newClock()
	l := NewLimiter(LimiterConfig{MaxEntries: 1, IPFailBurst: 1, Now: c.now})
	l.ReserveIPFailure("a")
	l.ReserveIPFailure("b") // evicts a
	l.RefundIPFailure("a")  // must not evict b in turn
	if ok, _ := l.ReserveIPFailure("b"); ok {
		t.Error("refund of an evicted key replaced another IP's bucket")
	}
}

func TestLimiter_ConcurrentUse(t *testing.T) {
	l := NewLimiter(LimiterConfig{MaxEntries: 8})
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				call(l, hash(i%20), "ip", (i+g)%3 != 0)
			}
		}()
	}
	wg.Wait()
	if len(l.validated) > 8 || len(l.validated) != l.order.Len() {
		t.Errorf("cache size = %d/%d, want at most 8 and equal", len(l.validated), l.order.Len())
	}
}
