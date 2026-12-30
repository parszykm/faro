package httpapi

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSameOriginGuard(t *testing.T) {
	cases := []struct {
		name         string
		publicOrigin string
		host         string
		origin       string
		fetchSite    string
		xFwdHost     string
		wantOK       bool
	}{
		{
			name:      "same_origin_header_and_matching_origin",
			host:      "parszykm-faro.fly.dev",
			origin:    "https://parszykm-faro.fly.dev",
			fetchSite: "same-origin",
			wantOK:    true,
		},
		{
			name:   "vite_dev_proxy_host_matches_origin",
			host:   "localhost:5173",
			origin: "http://localhost:5173",
			wantOK: true,
		},
		{
			name:      "same_origin_fetch_site_without_origin",
			host:      "parszykm-faro.fly.dev",
			fetchSite: "same-origin",
			wantOK:    true,
		},
		{
			name:      "cross_site_rejected",
			host:      "parszykm-faro.fly.dev",
			origin:    "https://evil.example",
			fetchSite: "cross-site",
			wantOK:    false,
		},
		{
			name:      "same_site_subdomain_rejected",
			host:      "app.faro.example",
			origin:    "https://other.faro.example",
			fetchSite: "same-site",
			wantOK:    false,
		},
		{
			name:   "missing_both_headers_rejected",
			host:   "parszykm-faro.fly.dev",
			wantOK: false,
		},
		{
			name:     "spoofed_x_forwarded_host_ignored",
			host:     "parszykm-faro.fly.dev",
			origin:   "https://evil.example",
			xFwdHost: "evil.example",
			wantOK:   false,
		},
		{
			name:         "public_origin_exact_match_accepted",
			publicOrigin: "https://parszykm-faro.fly.dev",
			host:         "internal-host:8080",
			origin:       "https://parszykm-faro.fly.dev",
			wantOK:       true,
		},
		{
			name:         "public_origin_wrong_scheme_rejected",
			publicOrigin: "https://parszykm-faro.fly.dev",
			host:         "parszykm-faro.fly.dev",
			origin:       "http://parszykm-faro.fly.dev",
			wantOK:       false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := &OwnerAPI{publicOrigin: tc.publicOrigin}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/venue", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			if tc.xFwdHost != "" {
				req.Header.Set("X-Forwarded-Host", tc.xFwdHost)
			}
			if got := api.isSameOrigin(req); got != tc.wantOK {
				t.Fatalf("isSameOrigin = %v, want %v", got, tc.wantOK)
			}
		})
	}
}

func TestClientIP_TrustFlyHeadersToggle(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Fly-Client-IP", "203.0.113.42")

	untrusted := &OwnerAPI{trustFlyHeaders: false}
	if got := untrusted.clientIP(req); got != "127.0.0.1" {
		t.Fatalf("untrusted clientIP = %q, want 127.0.0.1", got)
	}

	trusted := &OwnerAPI{trustFlyHeaders: true}
	if got := trusted.clientIP(req); got != "203.0.113.42" {
		t.Fatalf("trusted clientIP = %q, want 203.0.113.42", got)
	}
}

func TestClientIP_LimiterKeys(t *testing.T) {
	cases := []struct{ name, remoteAddr, flyIP, want string }{
		{"ipv4_remote", "192.0.2.1:1234", "", "192.0.2.1"},
		{"ipv6_grouped_by_64", "[2001:db8:1:2:aaaa::1]:1234", "", "2001:db8:1:2::/64"},
		{"ipv6_same_64_same_key", "[2001:db8:1:2:bbbb::9]:1234", "", "2001:db8:1:2::/64"},
		{"ipv6_from_fly", "127.0.0.1:1", "2001:db8:1:3::5", "2001:db8:1:3::/64"},
		{"ipv4_mapped", "[::ffff:192.0.2.1]:1234", "", "192.0.2.1"},
		{"malformed_fly_header_falls_back", "192.0.2.1:1234", "not-an-ip", "192.0.2.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.flyIP != "" {
				req.Header.Set("Fly-Client-IP", tc.flyIP)
			}
			if got := (&OwnerAPI{trustFlyHeaders: true}).clientIP(req); got != tc.want {
				t.Fatalf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	for _, secure := range []bool{true, false} {
		api := &OwnerAPI{cookieSecure: secure}
		rec := httptest.NewRecorder()
		api.setSessionCookie(rec, "token", time.Now().Add(time.Hour))
		api.clearSessionCookie(rec)
		cookies := rec.Result().Cookies()
		if len(cookies) != 2 {
			t.Fatalf("cookies = %d, want 2", len(cookies))
		}
		for _, c := range cookies {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Secure != secure {
				t.Errorf("cookie %+v: want HttpOnly, SameSite=Lax, Path=/, Secure=%v", c, secure)
			}
		}
		if cookies[1].MaxAge >= 0 {
			t.Errorf("cleared cookie MaxAge = %d, want negative", cookies[1].MaxAge)
		}
	}
}

func newLimitsServer(t *testing.T, api *OwnerAPI, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	// The production middleware must not hide the connection's deadline support.
	srv := httptest.NewServer(loggingAndRecovery(slog.New(slog.DiscardHandler), api.withRequestLimits(h)))
	t.Cleanup(srv.Close)
	return srv
}

func TestRequestLimits_StalledBody(t *testing.T) {
	api := &OwnerAPI{requestTimeout: 5 * time.Second, bodyTimeout: 100 * time.Millisecond}
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    int
	}{
		{"body_is_read", func(w http.ResponseWriter, r *http.Request) {
			var dst struct{}
			if decodeJSON(w, r, &dst) {
				w.WriteHeader(http.StatusOK)
			}
		}, http.StatusRequestTimeout},
		{"body_is_never_read", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusForbidden, "rejected")
		}, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newLimitsServer(t, api, tc.handler)
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			fmt.Fprint(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{")

			br := bufio.NewReader(conn)
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.want)
			}
			if _, err := br.ReadByte(); err != io.EOF {
				t.Fatalf("connection after stalled body: err = %v, want EOF", err)
			}
		})
	}
}

func TestRequestLimits_HandlerDeadline(t *testing.T) {
	// The body deadline is much shorter than the handler's work: once the body
	// is read, its expiry must not cancel the request.
	t.Run("body_deadline_does_not_cancel_handler", func(t *testing.T) {
		api := &OwnerAPI{requestTimeout: 5 * time.Second, bodyTimeout: 50 * time.Millisecond}
		srv := newLimitsServer(t, api, func(w http.ResponseWriter, r *http.Request) {
			var dst struct{}
			if !decodeJSON(w, r, &dst) {
				return
			}
			select {
			case <-r.Context().Done():
				w.WriteHeader(http.StatusInternalServerError)
			case <-time.After(250 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			}
		})
		assertPostStatus(t, srv, http.StatusOK)
	})

	t.Run("slow_work_returns_503", func(t *testing.T) {
		api := &OwnerAPI{
			requestTimeout: 50 * time.Millisecond,
			bodyTimeout:    time.Second,
			logger:         slog.New(slog.DiscardHandler),
		}
		srv := newLimitsServer(t, api, func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			api.writeInternalError(w, r, "slow", r.Context().Err())
		})
		assertPostStatus(t, srv, http.StatusServiceUnavailable)
	})
}

func assertPostStatus(t *testing.T, srv *httptest.Server, want int) {
	t.Helper()
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("status = %d, want %d", resp.StatusCode, want)
	}
}
