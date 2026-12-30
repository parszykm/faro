package httpapi

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	// defaultRequestTimeout bounds database work and the password-hash queue.
	defaultRequestTimeout = 15 * time.Second
	// defaultBodyTimeout bounds how long a client may take to send its body.
	defaultBodyTimeout = 10 * time.Second
)

// withRequestLimits puts a deadline on the request context and on reading the
// request body. The server has no global timeouts because of SSE streams, so
// ordinary API routes opt in here. The read deadline also covers net/http
// draining a body that no handler has read; decodeJSON clears it on success.
func (a *OwnerAPI) withRequestLimits(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 {
			// Unsupported only by test recorders, which have no connection.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(a.bodyTimeout))
		}
		ctx, cancel := context.WithTimeout(r.Context(), a.requestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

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

// clientIP returns the rate-limiting key for the client address. IPv6 clients
// are grouped by /64, because one subscriber usually controls a whole /64.
func (a *OwnerAPI) clientIP(r *http.Request) string {
	if a.trustFlyHeaders {
		if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("Fly-Client-IP"))); err == nil {
			return ipLimitKey(addr)
		}
	}
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ipLimitKey(ap.Addr())
	}
	return r.RemoteAddr
}

func ipLimitKey(addr netip.Addr) string {
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}
