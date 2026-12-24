package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	defaultReadyPingTimeout = 5 * time.Second
	defaultReadyCacheTTL    = 5 * time.Second
)

func handleHealthz(version string) http.HandlerFunc {
	payload, err := json.Marshal(struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}{
		Status:  "ok",
		Version: version,
	})
	if err != nil {
		// Marshaling a two-string struct cannot fail.
		panic(err)
	}
	payload = append(payload, '\n')

	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}
}

type pingFlight struct {
	done chan struct{}
	ok   bool
}

type readyChecker struct {
	pinger      Pinger
	logger      *slog.Logger
	stopping    <-chan struct{}
	pingTimeout time.Duration
	cacheTTL    time.Duration
	now         func() time.Time

	mu        sync.Mutex
	cached    bool
	cachedOK  bool
	expiresAt time.Time
	inFlight  *pingFlight
}

func newReadyChecker(pinger Pinger, logger *slog.Logger, stopping <-chan struct{}) *readyChecker {
	return &readyChecker{
		pinger:      pinger,
		logger:      logger,
		stopping:    stopping,
		pingTimeout: defaultReadyPingTimeout,
		cacheTTL:    defaultReadyCacheTTL,
		now:         time.Now,
	}
}

func (c *readyChecker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ok, canceled := c.check(r.Context())
	if canceled {
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if ok {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"status\":\"ok\"}\n"))
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte("{\"status\":\"unavailable\"}\n"))
}

// check returns the cached or shared-in-flight readiness result. Each caller
// respects its own request context while waiting, while the ping itself runs
// on a server-scoped context so an early client disconnect cannot abort the
// ping for other callers or poison the cache.
func (c *readyChecker) check(ctx context.Context) (ok bool, callerCanceled bool) {
	if c.pinger == nil {
		return false, false
	}

	c.mu.Lock()
	if c.cached && c.now().Before(c.expiresAt) {
		cachedOK := c.cachedOK
		c.mu.Unlock()
		return cachedOK, false
	}
	flight := c.inFlight
	if flight == nil {
		flight = &pingFlight{done: make(chan struct{})}
		c.inFlight = flight
		go c.runPing(flight)
	}
	c.mu.Unlock()

	select {
	case <-flight.done:
		return flight.ok, false
	case <-ctx.Done():
		return false, true
	}
}

func (c *readyChecker) runPing(flight *pingFlight) {
	ok := false
	defer func() {
		flight.ok = ok
		c.mu.Lock()
		c.cached = true
		c.cachedOK = ok
		c.expiresAt = c.now().Add(c.cacheTTL)
		c.inFlight = nil
		c.mu.Unlock()
		close(flight.done)
	}()

	pingCtx, cancel := context.WithTimeout(context.Background(), c.pingTimeout)
	defer cancel()

	if c.stopping != nil {
		stopDone := make(chan struct{})
		defer close(stopDone)
		go func() {
			select {
			case <-c.stopping:
				cancel()
			case <-stopDone:
			}
		}()
	}

	if err := c.pinger.Ping(pingCtx); err != nil {
		c.logger.Error("readiness check failed", "err", err)
		return
	}
	ok = true
}
