package httpapi

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func withNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// requireSameOrigin guards state-changing browser routes against cross-site
// requests using Fetch Metadata (Sec-Fetch-Site) and Origin host comparison.
// X-Forwarded-Host is never trusted.
func (a *OwnerAPI) requireSameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.isSameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross-origin request rejected")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *OwnerAPI) isSameOrigin(r *http.Request) bool {
	fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	origin := strings.TrimSpace(r.Header.Get("Origin"))

	if fetchSite != "" {
		if fetchSite != "same-origin" {
			return false
		}
		if origin != "" {
			return a.originMatches(origin, r.Host)
		}
		return true
	}

	if origin == "" {
		return false
	}
	return a.originMatches(origin, r.Host)
}

func (a *OwnerAPI) originMatches(origin, requestHost string) bool {
	u, err := url.Parse(origin)
	if err != nil ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		u.Host == "" ||
		u.User != nil ||
		u.Path != "" ||
		u.RawQuery != "" ||
		u.Fragment != "" {
		return false
	}
	if a.publicOrigin != "" {
		return strings.EqualFold(u.Scheme+"://"+u.Host, a.publicOrigin)
	}
	return requestHost != "" && strings.EqualFold(u.Host, requestHost)
}

func (a *OwnerAPI) clientIP(r *http.Request) string {
	if a.trustFlyHeaders {
		if ip := strings.TrimSpace(r.Header.Get("Fly-Client-IP")); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
