package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/parszykm/faro/internal/auth"
)

const ownerSessionCookieName = "faro_owner_session"

type ownerSessionKey struct{}

func withOwnerSession(ctx context.Context, sess auth.Session) context.Context {
	return context.WithValue(ctx, ownerSessionKey{}, sess)
}

func ownerSessionFromContext(ctx context.Context) (auth.Session, bool) {
	sess, ok := ctx.Value(ownerSessionKey{}).(auth.Session)
	return sess, ok
}

func (a *OwnerAPI) setSessionCookie(w http.ResponseWriter, rawToken string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     ownerSessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  expiresAt.UTC(),
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *OwnerAPI) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     ownerSessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *OwnerAPI) requireOwnerSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(ownerSessionCookieName)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}

		// Stream routes have no request deadline, so limit the lookup here.
		ctx, cancel := context.WithTimeout(r.Context(), a.requestTimeout)
		sess, err := a.auth.Authenticate(ctx, cookie.Value)
		if err != nil {
			if errors.Is(err, auth.ErrUnauthenticated) {
				cancel()
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			a.writeOpError(ctx, w, r, "authenticate owner session failed", err)
			cancel()
			return
		}
		cancel()

		if sess.Refreshed {
			a.setSessionCookie(w, cookie.Value, sess.ExpiresAt)
		}

		next.ServeHTTP(w, r.WithContext(withOwnerSession(r.Context(), sess)))
	})
}
