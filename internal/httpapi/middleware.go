package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"
)

type requestIDKey struct{}

// RequestID returns the server-generated request ID stored in ctx, if any.
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey{}).(string)
	return v
}

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Errorf("httpapi: generate request id: %w", err))
	}
	return hex.EncodeToString(b[:])
}

// responseRecorder tracks response status and bytes written while exposing
// Unwrap so http.ResponseController can flush and set per-write deadlines
// for streaming responses.
type responseRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (r *responseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *responseRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	// 1xx responses are informational; the final status is still to come.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		r.ResponseWriter.WriteHeader(code)
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	n, err := r.ResponseWriter.Write(p)
	r.bytes += int64(n)
	return n, err
}

// FlushError records the implicit 200 that a flush before the first write sends.
func (r *responseRecorder) FlushError() error {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(r.ResponseWriter).Flush()
}

// loggingAndRecovery assigns a server-generated X-Request-ID, recovers panics
// (re-raising http.ErrAbortHandler), and emits one structured log line with an
// explicit allowlist of safe fields (never paths, query strings, headers, or
// client IPs).
func loggingAndRecovery(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := newRequestID()
		w.Header().Set("X-Request-ID", reqID)

		// ServeMux sets Pattern on the *http.Request passed to it, so read
		// Pattern back from req after next returns.
		req := r.WithContext(withRequestID(r.Context(), reqID))
		rw := &responseRecorder{ResponseWriter: w}

		aborted := false // panicked after the response had started

		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(http.ErrAbortHandler)
				}
				logger.Error("http handler panic",
					"request_id", reqID,
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)
				if !rw.wroteHeader {
					http.Error(rw, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				} else {
					aborted = true
				}
			}

			status := rw.status
			if !rw.wroteHeader {
				status = http.StatusOK
			}
			route := req.Pattern
			if route == "" {
				route = "unmatched"
			}

			// Suppress noisy healthy probe logs; always log failures.
			if !aborted && (route == "GET /healthz" || route == "GET /readyz") && status < http.StatusBadRequest {
				return
			}

			level := slog.LevelInfo
			if aborted || status >= http.StatusInternalServerError {
				level = slog.LevelError
			}
			logger.Log(req.Context(), level, "http request",
				"request_id", reqID,
				"method", req.Method,
				"route", route,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"bytes", rw.bytes,
			)

			if aborted {
				// Cut the connection so the client cannot mistake a
				// truncated body for a complete response.
				panic(http.ErrAbortHandler)
			}
		}()

		next.ServeHTTP(rw, req)
	})
}
