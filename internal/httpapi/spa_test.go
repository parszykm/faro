package httpapi_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/device"
	"github.com/parszykm/faro/internal/httpapi"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/queue"
	"github.com/parszykm/faro/internal/realtime"
	"github.com/parszykm/faro/internal/venue"
)

func newTestSPAHandler(spaFS fstest.MapFS) http.Handler {
	ownerAPI := httpapi.NewOwnerAPI(httpapi.OwnerAPIConfig{
		Auth:              auth.NewService(nil),
		Venues:            venue.NewService(nil),
		Lamps:             lamp.NewService(nil),
		Limiter:           auth.NewLoginLimiter(auth.LoginLimiterConfig{}),
		PairingLimiter:    auth.NewAttemptLimiter(auth.AttemptLimiterConfig{}),
		BarAccess:         barauth.NewService(nil),
		Queue:             queue.NewService(nil),
		Hub:               realtime.NewHub(realtime.HubConfig{}),
		DeviceLimiter:     device.NewLimiter(device.LimiterConfig{}),
		BarPairingLimiter: auth.NewAttemptLimiter(auth.AttemptLimiterConfig{}),
		Logger:            slog.New(slog.DiscardHandler),
		SPA:               spaFS,
	})
	return httpapi.NewRouter(httpapi.Config{
		Pinger:      stubPinger{},
		Version:     "test-sha",
		Logger:      slog.New(slog.DiscardHandler),
		ExtraRoutes: ownerAPI.Register,
	})
}

func TestSPA_RoutingAssetsAndAPIFallback(t *testing.T) {
	spaFS := fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><html><body>faro-spa</body></html>")},
		"assets/app-123.js": {Data: []byte("console.log('faro');")},
	}
	h := newTestSPAHandler(spaFS)

	for _, path := range []string{"/", "/login", "/app", "/bar", "/bar/pair", "/unknown/client/route"} {
		t.Run("fallback_"+path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "faro-spa") {
				t.Fatalf("GET %s body = %q, want index.html", path, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("GET %s Cache-Control = %q, want no-cache", path, got)
			}
			if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
				t.Errorf("GET %s X-Frame-Options = %q, want DENY", path, got)
			}
		})
	}

	t.Run("hashed_asset_immutable_cache", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
			t.Errorf("Cache-Control = %q, want immutable", got)
		}
	})

	t.Run("missing_asset_returns_404_not_index_html", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app-old.js", nil))
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "faro-spa") {
			t.Fatalf("GET missing asset = %d %q, want 404 without index.html", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
	})

	t.Run("unknown_api_returns_json_404_not_index_html", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/does-not-exist", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}
		var payload map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload["error"] == "" {
			t.Fatalf("body = %q, want JSON error object", rec.Body.String())
		}
	})

	t.Run("non_get_on_spa_returns_405_with_allow", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /login status = %d, want 405", rec.Code)
		}
		if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Errorf("Allow = %q, want GET, HEAD", got)
		}
	})

	t.Run("missing_index_html_returns_503", func(t *testing.T) {
		emptyHandler := newTestSPAHandler(fstest.MapFS{".gitkeep": {Data: nil}})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		emptyHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /login without index.html status = %d, want 503", rec.Code)
		}
	})
}

func TestRouterComposition_NoRouteConflicts(t *testing.T) {
	// Must build without a ServeMux pattern-conflict panic.
	h := newTestSPAHandler(fstest.MapFS{"index.html": {Data: []byte("<html>spa</html>")}})
	srv := httptest.NewServer(h)
	defer srv.Close()

	// These routes reach their own handlers, not the SPA fallback.
	for path, want := range map[string]int{
		"/healthz":             http.StatusOK,
		"/readyz":              http.StatusOK,
		"/api/v1/bar/queue":    http.StatusUnauthorized,
		"/api/v1/bar/stream":   http.StatusUnauthorized,
		"/api/v1/venue/stream": http.StatusUnauthorized,
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want || !json.Valid(body) {
			t.Errorf("GET %s = %d %q, want %d with a JSON body", path, resp.StatusCode, body, want)
		}
	}
}
