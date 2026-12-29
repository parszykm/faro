package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
