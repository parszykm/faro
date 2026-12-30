package auth

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestLoginLimiter_PairBurstRefillAndIPCharge(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{
		MaxEntries: 64,
		IPBurst:    4,
		IPRefill:   10 * time.Second,
		PairBurst:  2,
		PairRefill: 15 * time.Second,
		Now:        func() time.Time { return now },
	})
	check := func(step, ip, email string, wantOK bool, wantRetry time.Duration) {
		t.Helper()
		if ok, retry := lim.Allow(ip, email); ok != wantOK || retry != wantRetry {
			t.Fatalf("%s: Allow = (%v, %v), want (%v, %v)", step, ok, retry, wantOK, wantRetry)
		}
	}

	check("1st attempt", "10.0.0.1", "owner@faro.test", true, 0)
	check("2nd attempt", "10.0.0.1", "owner@faro.test", true, 0)
	check("pair exhausted", "10.0.0.1", "owner@faro.test", false, 15*time.Second)
	check("other email, last IP token", "10.0.0.1", "other@faro.test", true, 0)
	// The pair denial above was charged to the IP, so polling is not free.
	check("IP exhausted", "10.0.0.1", "fresh@faro.test", false, 10*time.Second)
	check("other IP unaffected", "10.0.0.2", "owner@faro.test", true, 0)

	now = now.Add(15 * time.Second)
	check("after refill", "10.0.0.1", "owner@faro.test", true, 0)
}

func TestLoginLimiter_SingleIPCannotLockOutOwner(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{Now: func() time.Time { return now }})

	// Ten minutes of constant polling from one address, with default limits.
	for range 600 {
		now = now.Add(time.Second)
		lim.Allow("203.0.113.9", "owner@faro.test")
	}
	if ok, retry := lim.Allow("198.51.100.7", "owner@faro.test"); !ok {
		t.Fatalf("owner on another IP is locked out (retry after %v)", retry)
	}
}

func TestLoginLimiter_EmailWideLimitBoundsDistributedGuessing(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{Now: func() time.Time { return now }})

	allowed := 0
	for i := range 200 {
		if ok, _ := lim.Allow(fmt.Sprintf("ip-%d", i), "owner@faro.test"); ok {
			allowed++
		}
	}
	if allowed != DefaultEmailBurst {
		t.Fatalf("attempts allowed from 200 IPs = %d, want %d", allowed, DefaultEmailBurst)
	}
}

func TestLoginLimiter_LimitedIPCannotTouchEmailBuckets(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{
		MaxEntries: 8,
		IPBurst:    3,
		Now:        func() time.Time { return now },
	})
	for i := range 50 {
		lim.Allow("203.0.113.9", fmt.Sprintf("random-%d@faro.test", i))
	}
	if pairs, mails := len(lim.pairLRU.entries), len(lim.mailLRU.entries); pairs != 3 || mails != 3 {
		t.Fatalf("bucket counts = (%d pairs, %d emails), want 3 each", pairs, mails)
	}
}

func TestLoginLimiter_BoundedLRUEviction(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{
		MaxEntries: 2,
		IPBurst:    1,
		IPRefill:   time.Minute,
		Now:        func() time.Time { return now },
	})

	// Exhaust key-1.
	if ok, _ := lim.Allow("ip-1", ""); !ok {
		t.Fatal("ip-1 first call should pass")
	}
	if ok, _ := lim.Allow("ip-1", ""); ok {
		t.Fatal("ip-1 second call should be limited")
	}

	// Insert ip-2 and ip-3 to evict ip-1 (capacity = 2).
	if ok, _ := lim.Allow("ip-2", ""); !ok {
		t.Fatal("ip-2 should pass")
	}
	if ok, _ := lim.Allow("ip-3", ""); !ok {
		t.Fatal("ip-3 should pass")
	}
	if got := len(lim.ipLRU.entries); got != 2 {
		t.Fatalf("ipLRU size = %d, want 2", got)
	}

	// ip-1 was evicted, so it gets a fresh bucket.
	if ok, _ := lim.Allow("ip-1", ""); !ok {
		t.Fatal("ip-1 after LRU eviction should get a fresh bucket")
	}
}

func TestLoginLimiter_ConcurrentSafety(t *testing.T) {
	lim := NewLoginLimiter(LoginLimiterConfig{MaxEntries: 16})
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				lim.Allow(fmt.Sprintf("10.0.0.%d", id), fmt.Sprintf("user-%d@faro.test", i%5))
			}
		}(g)
	}
	wg.Wait()
}
