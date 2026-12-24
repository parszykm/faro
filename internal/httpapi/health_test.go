package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePinger struct {
	fn    func(ctx context.Context) error
	calls atomic.Int32
}

func (f *fakePinger) Ping(ctx context.Context) error {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx)
	}
	return nil
}

func TestHealthz_NeverCallsPinger(t *testing.T) {
	pinger := &fakePinger{
		fn: func(context.Context) error {
			return errors.New("db is down")
		},
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	h := NewRouter(Config{
		Pinger:  pinger,
		Version: "abc1234",
		Logger:  logger,
	})

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" || body.Version != "abc1234" {
		t.Errorf("body = %+v, want {Status:ok Version:abc1234}", body)
	}
	if pinger.calls.Load() != 0 {
		t.Errorf("pinger called %d times, want 0", pinger.calls.Load())
	}
	if logBuf.Len() != 0 {
		t.Errorf("expected no log output for healthy /healthz, got: %s", logBuf.String())
	}
}

func TestReadyz_FailureHidesErrorAndCachesBothOutcomes(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	const internalErr = "dial tcp 10.0.0.1:5432: secret internal details"

	pinger := &fakePinger{
		fn: func(context.Context) error {
			if fail.Load() {
				return errors.New(internalErr)
			}
			return nil
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	checker := newReadyChecker(pinger, logger, nil)
	checker.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	call := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		checker.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		return rec
	}

	// First call fails -> 503 without leaking error text.
	rec1 := call()
	if rec1.Code != http.StatusServiceUnavailable {
		t.Fatalf("first status = %d, want 503", rec1.Code)
	}
	if got := rec1.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(rec1.Body.String(), internalErr) {
		t.Fatalf("response body leaked error details: %s", rec1.Body.String())
	}
	if !strings.Contains(logBuf.String(), internalErr) {
		t.Errorf("expected error to be logged, got: %s", logBuf.String())
	}

	// Second call within 5 s serves cached 503 without calling pinger again.
	rec2 := call()
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("cached failure status = %d, want 503", rec2.Code)
	}
	if pinger.calls.Load() != 1 {
		t.Fatalf("pinger calls during 503 cache window = %d, want 1", pinger.calls.Load())
	}

	// Advance past 5 s TTL and recover DB -> 200, cached for next 5 s.
	fail.Store(false)
	clockMu.Lock()
	now = now.Add(defaultReadyCacheTTL + time.Millisecond)
	clockMu.Unlock()

	rec3 := call()
	if rec3.Code != http.StatusOK {
		t.Fatalf("recovered status = %d, want 200", rec3.Code)
	}
	rec4 := call()
	if rec4.Code != http.StatusOK {
		t.Fatalf("cached ok status = %d, want 200", rec4.Code)
	}
	if pinger.calls.Load() != 2 {
		t.Fatalf("pinger calls after recovery + cached ok = %d, want 2", pinger.calls.Load())
	}
}

func TestReadyz_ConcurrentRequestsShareOnePing(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	pinger := &fakePinger{
		fn: func(ctx context.Context) error {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	checker := newReadyChecker(pinger, slog.New(slog.DiscardHandler), nil)

	const callers = 8
	var wg sync.WaitGroup
	codes := make([]int, callers)
	for i := range callers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			checker.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			codes[idx] = rec.Code
		}(i)
	}

	<-started
	time.Sleep(25 * time.Millisecond) // let all callers coalesce onto the flight
	close(release)
	wg.Wait()

	if got := pinger.calls.Load(); got != 1 {
		t.Fatalf("concurrent pinger calls = %d, want 1", got)
	}
	for i, code := range codes {
		if code != http.StatusOK {
			t.Errorf("caller %d status = %d, want 200", i, code)
		}
	}
}

func TestReadyz_EarlyCallerDisconnectDoesNotPoisonCache(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	pinger := &fakePinger{
		fn: func(ctx context.Context) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	checker := newReadyChecker(pinger, slog.New(slog.DiscardHandler), nil)

	// Caller 1 initiates the ping and disconnects immediately.
	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		rec := httptest.NewRecorder()
		checker.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx1))
	}()

	<-started

	// Caller 2 joins the same in-flight ping.
	rec2 := httptest.NewRecorder()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		checker.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	}()

	time.Sleep(15 * time.Millisecond)
	cancel1()
	<-done1 // Caller 1 returned promptly without waiting for release.

	// Complete the ping; Caller 2 must get 200 and cache must store 200.
	close(release)
	<-done2

	if rec2.Code != http.StatusOK {
		t.Fatalf("caller 2 status = %d, want 200", rec2.Code)
	}
	if got := pinger.calls.Load(); got != 1 {
		t.Fatalf("pinger calls = %d, want 1", got)
	}

	// Caller 3 hits the cache and must also observe 200 without a new ping.
	rec3 := httptest.NewRecorder()
	checker.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec3.Code != http.StatusOK {
		t.Fatalf("caller 3 cached status = %d, want 200", rec3.Code)
	}
	if got := pinger.calls.Load(); got != 1 {
		t.Fatalf("pinger calls after cached hit = %d, want 1", got)
	}
}

func TestReadyz_TimeoutAndShutdownCancelPing(t *testing.T) {
	t.Run("timeout_returns_503", func(t *testing.T) {
		pinger := &fakePinger{
			fn: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		checker := newReadyChecker(pinger, slog.New(slog.DiscardHandler), nil)
		checker.pingTimeout = 30 * time.Millisecond

		rec := httptest.NewRecorder()
		checker.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})

	t.Run("stopping_cancels_inflight_ping", func(t *testing.T) {
		stopping := make(chan struct{})
		started := make(chan struct{})
		pinger := &fakePinger{
			fn: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			},
		}
		checker := newReadyChecker(pinger, slog.New(slog.DiscardHandler), stopping)

		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			checker.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		}()

		<-started
		close(stopping)

		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("readyz did not abort promptly on shutdown")
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})
}
