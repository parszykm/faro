package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/parszykm/faro/internal/barauth"
)

const (
	barSessionCookieName = "faro_bar_session"
	// barSessionCookiePath keeps the bar cookie away from the owner API, so
	// both can be used in one browser.
	barSessionCookiePath = "/api/v1/bar"
)

type barSessionKey struct{}

// barSessionFromContext returns the session stored by requireBarSession.
func barSessionFromContext(ctx context.Context) (barauth.Session, bool) {
	sess, ok := ctx.Value(barSessionKey{}).(barauth.Session)
	return sess, ok
}

func (a *OwnerAPI) setBarSessionCookie(w http.ResponseWriter, rawToken string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     barSessionCookieName,
		Value:    rawToken,
		Path:     barSessionCookiePath,
		Expires:  expiresAt.UTC(),
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *OwnerAPI) requireBarSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(barSessionCookieName)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}

		// Stream routes have no request deadline, so limit the lookup here.
		ctx, cancel := context.WithTimeout(r.Context(), a.requestTimeout)
		sess, err := a.barAccess.Authenticate(ctx, cookie.Value)
		if err != nil {
			if errors.Is(err, barauth.ErrUnauthenticated) {
				cancel()
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			a.writeOpError(ctx, w, r, "authenticate bar session failed", err)
			cancel()
			return
		}
		cancel()

		if sess.Refreshed {
			a.setBarSessionCookie(w, cookie.Value, sess.ExpiresAt)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), barSessionKey{}, sess)))
	})
}
