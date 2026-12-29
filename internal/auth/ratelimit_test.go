package auth

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestLoginLimiter_BurstRefillAndIsolation(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{
		MaxEntries:  64,
		IPBurst:     4,
		IPRefill:    10 * time.Second,
		EmailBurst:  2,
		EmailRefill: 15 * time.Second,
		Now:         func() time.Time { return now },
	})

	// Email bucket has burst 2.
	for i := range 2 {
		ok, retry := lim.Allow("10.0.0.1", "owner@faro.test")
		if !ok || retry != 0 {
			t.Fatalf("attempt %d: Allow = (%v, %v), want (true, 0)", i+1, ok, retry)
		}
	}

	// Third attempt for same email is rejected with retryAfter == 15s, and
	// must NOT burn the IP bucket.
	ok, retry := lim.Allow("10.0.0.1", "owner@faro.test")
	if ok || retry != 15*time.Second {
		t.Fatalf("3rd email attempt: Allow = (%v, %v), want (false, 15s)", ok, retry)
	}

	// IP 10.0.0.1 still has 2 tokens left for a different email.
	for i := range 2 {
		ok, retry := lim.Allow("10.0.0.1", fmt.Sprintf("other-%d@faro.test", i))
		if !ok || retry != 0 {
			t.Fatalf("other email %d: Allow = (%v, %v), want (true, 0)", i+1, ok, retry)
		}
	}

	// Now IP bucket is exhausted (burst 4 consumed).
	ok, retry = lim.Allow("10.0.0.1", "fresh@faro.test")
	if ok || retry != 10*time.Second {
		t.Fatalf("exhausted IP: Allow = (%v, %v), want (false, 10s)", ok, retry)
	}

	// Advance clock by 15s: both IP (10s) and owner@faro.test (15s) refill >= 1 token.
	now = now.Add(15 * time.Second)
	ok, retry = lim.Allow("10.0.0.1", "owner@faro.test")
	if !ok || retry != 0 {
		t.Fatalf("after 15s refill: Allow = (%v, %v), want (true, 0)", ok, retry)
	}
}

func TestLoginLimiter_BoundedLRUEviction(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	lim := NewLoginLimiter(LoginLimiterConfig{
		MaxEntries:  2,
		IPBurst:     1,
		IPRefill:    time.Minute,
		EmailBurst:  1,
		EmailRefill: time.Minute,
		Now:         func() time.Time { return now },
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
