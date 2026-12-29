// Package sseprobe is a temporary diagnostic for live-connection recovery on
// real tablets. It serves a page with a Server-Sent Events stream and can force
// the failures a tablet will meet.
//
// S-03 (live-fifo-bar-queue) removes this package.
package sseprobe

import (
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	minTokenLen = 32

	defaultPingInterval = 15 * time.Second
	defaultWriteTimeout = 10 * time.Second
	maxStreams          = 10

	maxFailSeconds  = 60
	maxStallSeconds = 120

	timeFormat = "2006-01-02T15:04:05.000Z07:00"
)

//go:embed page.html
var page []byte

// ValidateToken reports whether token is long enough and can be used as one URL
// path segment. The error never contains the token.
func ValidateToken(token string) error {
	if len(token) < minTokenLen {
		return fmt.Errorf("must be at least %d characters", minTokenLen)
	}
	for _, c := range []byte(token) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return errors.New("may contain only letters, digits, '-' and '_'")
		}
	}
	return nil
}

// Probe holds the open streams and the failure windows. Create it with New.
type Probe struct {
	token        string
	version      string
	stopping     <-chan struct{}
	startedAt    time.Time
	pingInterval time.Duration
	writeTimeout time.Duration

	mu        sync.Mutex
	streams   map[*stream]struct{}
	failUntil time.Time
}

type stream struct {
	closed     chan struct{} // closed by fail
	stallUntil time.Time     // guarded by Probe.mu
}

// New returns a probe guarded by token. Open streams end when stopping closes.
func New(token, version string, stopping <-chan struct{}) (*Probe, error) {
	if err := ValidateToken(token); err != nil {
		return nil, fmt.Errorf("probe token %w", err)
	}
	return &Probe{
		token:        token,
		version:      version,
		stopping:     stopping,
		startedAt:    time.Now(),
		pingInterval: defaultPingInterval,
		writeTimeout: defaultWriteTimeout,
		streams:      make(map[*stream]struct{}),
	}, nil
}

// Register adds the probe routes to mux. The token is a path wildcard, so
// request logs show only the route pattern. Patterns omit HTTP methods so
// guard verifies the token in constant time before method checks (wrong-token
// requests always receive 404 regardless of method).
func (p *Probe) Register(mux *http.ServeMux) {
	mux.HandleFunc("/_probe/{token}", p.guard(http.MethodGet, p.redirectToPage))
	mux.HandleFunc("/_probe/{token}/{$}", p.guard(http.MethodGet, p.servePage))
	mux.HandleFunc("/_probe/{token}/stream", p.guard(http.MethodGet, p.serveStream))
	mux.HandleFunc("/_probe/{token}/fail", p.guard(http.MethodPost, p.serveFail))
	mux.HandleFunc("/_probe/{token}/stall", p.guard(http.MethodPost, p.serveStall))
}

func (p *Probe) guard(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if subtle.ConstantTimeCompare([]byte(r.PathValue("token")), []byte(p.token)) != 1 {
			http.NotFound(w, r)
			return
		}
		if r.Method != method && !(method == http.MethodGet && r.Method == http.MethodHead) {
			w.Header().Set("Allow", method)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

// redirectToPage adds the trailing slash that the page's relative URLs need.
func (p *Probe) redirectToPage(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/_probe/"+p.token+"/", http.StatusTemporaryRedirect)
}

func (p *Probe) servePage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

func (p *Probe) serveStream(w http.ResponseWriter, r *http.Request) {
	s, status := p.open()
	if status != http.StatusOK {
		http.Error(w, http.StatusText(status), status)
		return
	}
	defer p.release(s)

	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	// Ensure net/http's finishRequest (chunked EOF flush) has a fresh bounded
	// deadline even if the stream was idle longer than writeTimeout.
	defer func() {
		_ = rc.SetWriteDeadline(time.Now().Add(p.writeTimeout))
	}()
	send := func(event string, data any) error {
		payload, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if err := rc.SetWriteDeadline(time.Now().Add(p.writeTimeout)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil {
			return err
		}
		return rc.SetWriteDeadline(time.Time{})
	}

	if err := send("state", map[string]string{
		"server_time":     formatTime(time.Now()),
		"version":         p.version,
		"process_started": formatTime(p.startedAt),
	}); err != nil {
		return
	}

	ticker := time.NewTicker(p.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if p.stalled(s) {
				continue
			}
			if err := send("ping", map[string]string{"server_time": formatTime(time.Now())}); err != nil {
				return
			}
		case <-s.closed:
			return
		case <-p.stopping:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// open registers a stream, or returns the status that refuses it.
func (p *Probe) open() (*stream, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Now().Before(p.failUntil) {
		return nil, http.StatusBadGateway
	}
	if len(p.streams) >= maxStreams {
		return nil, http.StatusServiceUnavailable
	}
	s := &stream{closed: make(chan struct{})}
	p.streams[s] = struct{}{}
	return s, http.StatusOK
}

func (p *Probe) release(s *stream) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.streams, s)
}

func (p *Probe) stalled(s *stream) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Now().Before(s.stallUntil)
}

// serveFail closes open streams and answers 502 to new ones for a while.
func (p *Probe) serveFail(w http.ResponseWriter, r *http.Request) {
	seconds, ok := parseSeconds(w, r, maxFailSeconds)
	if !ok {
		return
	}
	p.mu.Lock()
	until := time.Now().Add(time.Duration(seconds) * time.Second)
	p.failUntil = until
	for s := range p.streams {
		close(s.closed)
		delete(p.streams, s) // a second fail must not close it again
	}
	p.mu.Unlock()
	writeWindow(w, seconds, until)
}

// serveStall silences the streams that are open now. Later streams are normal.
func (p *Probe) serveStall(w http.ResponseWriter, r *http.Request) {
	seconds, ok := parseSeconds(w, r, maxStallSeconds)
	if !ok {
		return
	}
	p.mu.Lock()
	until := time.Now().Add(time.Duration(seconds) * time.Second)
	for s := range p.streams {
		s.stallUntil = until
	}
	p.mu.Unlock()
	writeWindow(w, seconds, until)
}

func parseSeconds(w http.ResponseWriter, r *http.Request, limit int) (int, bool) {
	n, err := strconv.Atoi(r.URL.Query().Get("seconds"))
	if err != nil || n < 1 || n > limit {
		http.Error(w, fmt.Sprintf("seconds must be between 1 and %d", limit), http.StatusBadRequest)
		return 0, false
	}
	return n, true
}

func writeWindow(w http.ResponseWriter, seconds int, until time.Time) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(struct {
		Seconds int    `json:"seconds"`
		Until   string `json:"until"`
	}{seconds, formatTime(until)})
}

func formatTime(t time.Time) string { return t.UTC().Format(timeFormat) }
