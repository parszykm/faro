package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/parszykm/faro/internal/httpapi"
)

type stubPinger struct{ err error }

func (s stubPinger) Ping(context.Context) error { return s.err }

func parseLogLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	scanner := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("unmarshal log line %q: %v", raw, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func TestMiddleware_LogsOnlySafeFieldsAndNeverLeaksSecrets(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	h := httpapi.NewRouter(httpapi.Config{
		Pinger:  stubPinger{},
		Version: "test-sha",
		Logger:  logger,
	})

	const (
		headerSecret   = "BearerHeaderSecret999"
		incomingReqID  = "ClientInjectedReqID888"
		querySecret    = "QueryParamSecret777"
		pathSecret     = "SecretPathSegment666"
		cookieSecret   = "SessionCookieSecret555"
		remoteIPSecret = "198.51.100.42"
	)

	req := httptest.NewRequest(http.MethodGet, "/"+pathSecret+"?token="+querySecret, nil)
	req.Header.Set("Authorization", "Bearer "+headerSecret)
	req.Header.Set("X-Request-ID", incomingReqID)
	req.Header.Set("Cookie", "session="+cookieSecret)
	req.RemoteAddr = remoteIPSecret + ":12345"

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	reqID := rec.Header().Get("X-Request-ID")
	if reqID == "" || reqID == incomingReqID {
		t.Fatalf("X-Request-ID = %q, want non-empty server-generated id (not %q)", reqID, incomingReqID)
	}

	rawLog := logBuf.String()
	for _, secret := range []string{headerSecret, incomingReqID, querySecret, pathSecret, cookieSecret, remoteIPSecret} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log output leaked %q:\n%s", secret, rawLog)
		}
	}

	lines := parseLogLines(t, &logBuf)
	if len(lines) != 1 {
		t.Fatalf("log line count = %d, want 1:\n%s", len(lines), rawLog)
	}
	entry := lines[0]

	allowedKeys := map[string]bool{
		"time":        true,
		"level":       true,
		"msg":         true,
		"request_id":  true,
		"method":      true,
		"route":       true,
		"status":      true,
		"duration_ms": true,
		"bytes":       true,
	}
	for k := range entry {
		if !allowedKeys[k] {
			t.Errorf("unexpected log field %q in %v", k, entry)
		}
	}
	if entry["request_id"] != reqID {
		t.Errorf("log request_id = %v, want %q", entry["request_id"], reqID)
	}
	if entry["method"] != http.MethodGet {
		t.Errorf("log method = %v, want GET", entry["method"])
	}
	if entry["route"] != "unmatched" {
		t.Errorf("log route = %v, want unmatched", entry["route"])
	}
	if entry["status"] != float64(http.StatusNotFound) {
		t.Errorf("log status = %v, want 404", entry["status"])
	}
}

func TestMiddleware_ProbeLogSuppressionAndLevels(t *testing.T) {
	t.Run("healthy_probes_silent", func(t *testing.T) {
		var logBuf bytes.Buffer
		h := httpapi.NewRouter(httpapi.Config{
			Pinger: stubPinger{},
			Logger: slog.New(slog.NewJSONHandler(&logBuf, nil)),
		})

		for _, path := range []string{"/healthz", "/readyz"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
			}
		}
		if logBuf.Len() != 0 {
			t.Fatalf("expected silent healthy probes, got:\n%s", logBuf.String())
		}
	})

	t.Run("failing_readyz_logged_at_error", func(t *testing.T) {
		var logBuf bytes.Buffer
		h := httpapi.NewRouter(httpapi.Config{
			Pinger: stubPinger{err: errors.New("db down")},
			Logger: slog.New(slog.NewJSONHandler(&logBuf, nil)),
		})

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}

		lines := parseLogLines(t, &logBuf)
		var foundAccess bool
		for _, l := range lines {
			if l["msg"] == "http request" {
				foundAccess = true
				if l["level"] != "ERROR" {
					t.Errorf("503 access log level = %v, want ERROR", l["level"])
				}
				if l["route"] != "GET /readyz" {
					t.Errorf("route = %v, want GET /readyz", l["route"])
				}
				if l["status"] != float64(http.StatusServiceUnavailable) {
					t.Errorf("status = %v, want 503", l["status"])
				}
			}
		}
		if !foundAccess {
			t.Fatalf("missing access log line for 503 /readyz:\n%s", logBuf.String())
		}
	})
}

func TestMiddleware_PanicRecovery(t *testing.T) {
	var logBuf bytes.Buffer
	h := httpapi.NewRouter(httpapi.Config{
		Pinger: stubPinger{},
		Logger: slog.New(slog.NewJSONHandler(&logBuf, nil)),
		ExtraRoutes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /panic-before", func(w http.ResponseWriter, r *http.Request) {
				panic("boom before write")
			})
			mux.HandleFunc("GET /panic-after", func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte("partial"))
				panic("boom after write")
			})
			mux.HandleFunc("GET /abort", func(w http.ResponseWriter, r *http.Request) {
				panic(http.ErrAbortHandler)
			})
		},
	})

	t.Run("before_write_returns_500_with_stack", func(t *testing.T) {
		logBuf.Reset()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic-before", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		reqID := rec.Header().Get("X-Request-ID")
		lines := parseLogLines(t, &logBuf)
		if len(lines) != 2 {
			t.Fatalf("got %d log lines, want 2 (panic + access):\n%s", len(lines), logBuf.String())
		}
		if lines[0]["msg"] != "http handler panic" || lines[0]["request_id"] != reqID || lines[0]["stack"] == "" {
			t.Errorf("unexpected panic log: %v", lines[0])
		}
		if lines[1]["status"] != float64(http.StatusInternalServerError) || lines[1]["level"] != "ERROR" {
			t.Errorf("unexpected access log after panic: %v", lines[1])
		}
	})

	t.Run("after_write_preserves_status_and_logs_stack", func(t *testing.T) {
		logBuf.Reset()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic-after", nil))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202", rec.Code)
		}
		if rec.Body.String() != "partial" {
			t.Fatalf("body = %q, want %q", rec.Body.String(), "partial")
		}
		lines := parseLogLines(t, &logBuf)
		if len(lines) != 2 || lines[0]["msg"] != "http handler panic" || lines[0]["stack"] == "" {
			t.Fatalf("unexpected logs for panic after write:\n%s", logBuf.String())
		}
	})

	t.Run("abort_handler_reraised", func(t *testing.T) {
		defer func() {
			rec := recover()
			if rec != http.ErrAbortHandler {
				t.Fatalf("recovered = %v, want http.ErrAbortHandler", rec)
			}
		}()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/abort", nil))
	})
}

func TestMiddleware_StreamFlushAndGracefulShutdown(t *testing.T) {
	stopping := make(chan struct{})
	streamOpened := make(chan struct{})

	h := httpapi.NewRouter(httpapi.Config{
		Pinger:   stubPinger{},
		Logger:   slog.New(slog.DiscardHandler),
		Stopping: stopping,
		ExtraRoutes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /stream", func(w http.ResponseWriter, r *http.Request) {
				rc := http.NewResponseController(w)
				if err := rc.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
					http.Error(w, "deadline failed: "+err.Error(), http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("event: ping\ndata: ok\n\n"))
				if err := rc.Flush(); err != nil {
					return
				}
				close(streamOpened)
				select {
				case <-stopping:
				case <-r.Context().Done():
				}
			})
		},
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: h}
	srv.RegisterOnShutdown(func() { close(stopping) })

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	resp, err := http.Get("http://" + ln.Addr().String() + "/stream")
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	// Prove the first event arrived via Flush() while the stream is still open.
	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != "event: ping" {
		t.Fatalf("first flushed line = %q (err=%v), want %q", scanner.Text(), scanner.Err(), "event: ping")
	}
	<-streamOpened

	// Shutdown must finish well within 1 s without an error even with the stream open.
	start := time.Now()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown error = %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Shutdown took %v, want <= 1s", elapsed)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("Serve error = %v, want http.ErrServerClosed", err)
	}
}
