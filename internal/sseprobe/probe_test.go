// S-03 (live-fifo-bar-queue) removes this package.

package sseprobe

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parszykm/faro/internal/httpapi"
)

const testToken = "test-token-0123456789-0123456789-abc"

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newServer runs the probe behind the real router and middleware.
func newServer(t *testing.T, pingInterval time.Duration) (base string, logs *syncBuffer) {
	t.Helper()
	probe, err := New(testToken, "test-sha", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	probe.pingInterval = pingInterval
	logs = &syncBuffer{}
	srv := httptest.NewServer(httpapi.NewRouter(httpapi.Config{
		Version:     "test-sha",
		Logger:      slog.New(slog.NewJSONHandler(logs, nil)),
		ExtraRoutes: probe.Register,
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv.URL + "/_probe/" + testToken, logs
}

type event struct {
	name string
	data map[string]string
}

// openStream returns the response and a channel of its events. The channel
// closes when the stream ends.
func openStream(t *testing.T, base string) (*http.Response, <-chan event) {
	t.Helper()
	resp, err := http.Get(base + "/stream")
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	events := make(chan event, 1000)
	go func() {
		defer close(events)
		var e event
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				e = event{name: name}
			} else if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				_ = json.Unmarshal([]byte(data), &e.data)
				events <- e
			}
		}
	}()
	return resp, events
}

func next(t *testing.T, events <-chan event, want string) event {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			t.Fatalf("stream ended, want event %q", want)
		}
		if e.name != want {
			t.Fatalf("event = %q, want %q", e.name, want)
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatalf("no event within 3s, want %q", want)
	}
	return event{}
}

func waitEnd(t *testing.T, events <-chan event) {
	t.Helper()
	timeout := time.After(time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("stream did not end within 1s")
		}
	}
}

func post(t *testing.T, url string) (*http.Response, map[string]any) {
	t.Helper()
	resp, err := http.Post(url, "", nil)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp, body
}

var probeRoutes = []struct{ method, path string }{
	{"GET", ""},
	{"GET", "/"},
	{"GET", "/stream"},
	{"POST", "/fail?seconds=1"},
	{"POST", "/stall?seconds=1"},
}

func TestProbe_WrongTokenOrNotConfiguredReturns404(t *testing.T) {
	probe, err := New(testToken, "test-sha", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	configured := httpapi.NewRouter(httpapi.Config{Logger: logger, ExtraRoutes: probe.Register})
	absent := httpapi.NewRouter(httpapi.Config{Logger: logger})

	for _, tc := range []struct {
		name    string
		handler http.Handler
		token   string
	}{
		{"wrong_token", configured, strings.Repeat("x", len(testToken))},
		{"token_prefix", configured, testToken[:len(testToken)-1]},
		{"not_configured", absent, testToken},
	} {
		for _, route := range probeRoutes {
			rec := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, httptest.NewRequest(route.method, "/_probe/"+tc.token+route.path, nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s: %s %q = %d, want 404", tc.name, route.method, route.path, rec.Code)
			}
			// Wrong HTTP method with invalid/absent token must also return 404,
			// never 405 before token verification.
			otherMethod := http.MethodPost
			if route.method == http.MethodPost {
				otherMethod = http.MethodGet
			}
			rec = httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, httptest.NewRequest(otherMethod, "/_probe/"+tc.token+route.path, nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s: wrong method %s %q = %d, want 404", tc.name, otherMethod, route.path, rec.Code)
			}
		}
	}

	// Valid token with wrong method returns 405 with Allow and security headers.
	rec := httptest.NewRecorder()
	configured.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_probe/"+testToken+"/fail", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Errorf("valid token wrong method: status=%d Allow=%q, want 405 POST", rec.Code, rec.Header().Get("Allow"))
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("valid token 405 headers = %v", rec.Header())
	}
}

func TestValidateToken(t *testing.T) {
	for token, valid := range map[string]bool{
		testToken:                       true,
		strings.Repeat("a", 32):         true,
		strings.Repeat("a", 31):         false,
		"":                              false,
		strings.Repeat("a", 31) + "/":   false,
		strings.Repeat("a", 32) + "\n":  false,
		strings.Repeat("a", 31) + " b ": false,
	} {
		err := ValidateToken(token)
		if (err == nil) != valid {
			t.Errorf("ValidateToken(%q) = %v, want valid=%v", token, err, valid)
		}
		if err != nil && token != "" && strings.Contains(err.Error(), token) {
			t.Errorf("error leaks token: %v", err)
		}
	}
}

func TestProbe_PageAndHeaders(t *testing.T) {
	base, _ := newServer(t, time.Hour)
	resp, err := http.Get(base) // follows the redirect to the trailing slash
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.HasSuffix(resp.Request.URL.Path, "/") || !bytes.Equal(body, page) {
		t.Fatalf("page: status %d, %d bytes", resp.StatusCode, len(body))
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("headers = %v", resp.Header)
	}
}

func TestProbe_StreamSendsStateThenPings(t *testing.T) {
	base, _ := newServer(t, 20*time.Millisecond)
	resp, events := openStream(t, base)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q", ct)
	}
	state := next(t, events, "state")
	if state.data["version"] != "test-sha" || state.data["server_time"] == "" || state.data["process_started"] == "" {
		t.Errorf("state = %v", state.data)
	}
	for range 3 {
		if ping := next(t, events, "ping"); ping.data["server_time"] == "" {
			t.Errorf("ping = %v", ping.data)
		}
	}
}

func TestProbe_StreamLimit(t *testing.T) {
	base, _ := newServer(t, time.Hour)
	var last *http.Response
	for range maxStreams {
		resp, events := openStream(t, base)
		next(t, events, "state")
		last = resp
	}
	refused, _ := openStream(t, base)
	if refused.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("stream %d status = %d, want 503", maxStreams+1, refused.StatusCode)
	}

	last.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, _ := openStream(t, base)
		if resp.StatusCode == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a closed stream did not free its slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProbe_FailReturns502ThenRecovers(t *testing.T) {
	base, _ := newServer(t, time.Hour)
	_, events := openStream(t, base)
	next(t, events, "state")

	resp, body := post(t, base+"/fail?seconds=1")
	if resp.StatusCode != http.StatusOK || body["seconds"] != 1.0 {
		t.Fatalf("fail = %d %v", resp.StatusCode, body)
	}
	until, err := time.Parse(time.RFC3339, body["until"].(string))
	if err != nil {
		t.Fatalf("until: %v", err)
	}
	waitEnd(t, events)

	if refused, _ := openStream(t, base); refused.StatusCode != http.StatusBadGateway {
		t.Fatalf("status during fail = %d, want 502", refused.StatusCode)
	}

	time.Sleep(time.Until(until) + 20*time.Millisecond)
	recovered, events := openStream(t, base)
	if recovered.StatusCode != http.StatusOK {
		t.Fatalf("status after fail = %d, want 200", recovered.StatusCode)
	}
	next(t, events, "state")
}

func TestProbe_StallSilencesOnlyOpenStreams(t *testing.T) {
	const interval = 20 * time.Millisecond
	base, _ := newServer(t, interval)
	_, stalled := openStream(t, base)
	next(t, stalled, "state")

	if resp, _ := post(t, base+"/stall?seconds=1"); resp.StatusCode != http.StatusOK {
		t.Fatalf("stall = %d", resp.StatusCode)
	}
	time.Sleep(2 * interval) // let a ping that was already being sent arrive
	for len(stalled) > 0 {
		<-stalled
	}

	_, fresh := openStream(t, base)
	next(t, fresh, "state")
	for range 5 {
		next(t, fresh, "ping")
	}
	if n := len(stalled); n != 0 {
		t.Fatalf("stalled stream received %d events", n)
	}
	next(t, stalled, "ping") // still open, and resumes after the window
}

func TestProbe_RejectsBadSeconds(t *testing.T) {
	base, _ := newServer(t, time.Hour)
	for _, path := range []string{
		"/fail", "/fail?seconds=0", "/fail?seconds=-1", "/fail?seconds=x", "/fail?seconds=61",
		"/stall", "/stall?seconds=121",
	} {
		if resp, _ := post(t, base+path); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", path, resp.StatusCode)
		}
	}
}

func TestProbe_TokenNeverLogged(t *testing.T) {
	base, logs := newServer(t, time.Hour)
	for _, route := range probeRoutes {
		if route.path == "/stream" {
			continue
		}
		req, _ := http.NewRequest(route.method, base+route.path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	// The fail window above is still open, so this logs an error line.
	resp, _ := openStream(t, base)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("stream = %d, want 502", resp.StatusCode)
	}

	want := "/_probe/{token}/stream"
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(logs.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("logs lack route %q:\n%s", want, logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if strings.Contains(logs.String(), testToken) {
		t.Fatalf("logs contain the probe token:\n%s", logs.String())
	}
}

// TestProbe_CleanEOFAfterWriteTimeoutElapses verifies that returning from
// serveStream after more than writeTimeout of idle silence still finishes the
// HTTP/1.1 chunked body cleanly rather than failing with an expired conn
// write deadline.
func TestProbe_CleanEOFAfterWriteTimeoutElapses(t *testing.T) {
	probe, err := New(testToken, "test-sha", nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	probe.pingInterval = time.Hour
	probe.writeTimeout = 40 * time.Millisecond

	srv := httptest.NewServer(httpapi.NewRouter(httpapi.Config{
		Version:     "test-sha",
		Logger:      slog.New(slog.DiscardHandler),
		ExtraRoutes: probe.Register,
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	base := srv.URL + "/_probe/" + testToken

	resp, err := http.Get(base + "/stream")
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	br := bufio.NewReader(resp.Body)
	for range 3 { // "event: state\n", "data: ...\n", "\n"
		if _, err := br.ReadString('\n'); err != nil {
			t.Fatalf("read state event: %v", err)
		}
	}

	// Wait longer than writeTimeout so a leaked deadline would have expired.
	time.Sleep(2 * probe.writeTimeout)

	if failResp, _ := post(t, base+"/fail?seconds=1"); failResp.StatusCode != http.StatusOK {
		t.Fatalf("fail = %d", failResp.StatusCode)
	}

	rest, err := io.ReadAll(br)
	if err != nil {
		t.Fatalf("stream did not terminate with clean EOF after idle > writeTimeout: %v (trailing=%q)", err, rest)
	}
}
