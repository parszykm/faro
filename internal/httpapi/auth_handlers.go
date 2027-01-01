package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/venue"
)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type ownerDTO struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type venueDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type sessionResponse struct {
	Owner ownerDTO  `json:"owner"`
	Venue *venueDTO `json:"venue"`
}

func toVenueDTO(v venue.Venue) *venueDTO {
	return &venueDTO{
		ID:        v.ID.String(),
		Name:      v.Name,
		CreatedAt: v.CreatedAt.UTC(),
	}
}

func (a *OwnerAPI) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password are required")
		return
	}

	// An invalid address has no account to protect, so only the IP limit applies.
	limitEmail, err := auth.NormalizeEmail(req.Email)
	if err != nil {
		limitEmail = ""
	}
	if ok, retryAfter := a.limiter.Allow(a.clientIP(r), limitEmail); !ok {
		setRetryAfter(w, retryAfter)
		writeError(w, http.StatusTooManyRequests, "too many login attempts, please try again later")
		return
	}

	rawToken, sess, err := a.auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeError(w, http.StatusUnauthorized, "invalid email or password")
			return
		}
		a.writeInternalError(w, r, "owner login failed", err)
		return
	}

	var venuePayload *venueDTO
	if sess.VenueID != nil {
		v, err := a.venues.Get(r.Context(), *sess.VenueID)
		if err != nil && !errors.Is(err, venue.ErrNotFound) {
			// The client never receives this token, so do not leave its session.
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
			defer cancel()
			_ = a.auth.Logout(cleanupCtx, rawToken)
			a.writeInternalError(w, r, "load owner venue on login failed", err)
			return
		}
		if err == nil {
			venuePayload = toVenueDTO(v)
		}
	}

	// Revoke any previous session carried by the request cookie (best effort)
	// so re-login never orphans old session rows. This comes last, so a failed
	// login attempt leaves the previous session usable.
	if prev, err := r.Cookie(ownerSessionCookieName); err == nil && prev.Value != "" {
		_ = a.logoutAndCloseStreams(r.Context(), prev.Value)
	}

	a.setSessionCookie(w, rawToken, sess.ExpiresAt)
	writeJSON(w, http.StatusOK, sessionResponse{
		Owner: ownerDTO{
			ID:    sess.OwnerID.String(),
			Email: sess.Email,
		},
		Venue: venuePayload,
	})
}

func (a *OwnerAPI) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(ownerSessionCookieName); err == nil && cookie.Value != "" {
		if err := a.logoutAndCloseStreams(r.Context(), cookie.Value); err != nil {
			// Keep the cookie: the session is still valid, so do not claim otherwise.
			a.writeInternalError(w, r, "revoke owner session failed", err)
			return
		}
	}
	a.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// logoutAndCloseStreams revokes the session of rawToken and closes its open
// event streams.
func (a *OwnerAPI) logoutAndCloseStreams(ctx context.Context, rawToken string) error {
	// Logout does not report the session id, so look it up first. If that
	// fails, still log out: the streams then end at their next session check.
	sess, authErr := a.auth.Authenticate(ctx, rawToken)
	if err := a.auth.Logout(ctx, rawToken); err != nil {
		return err
	}
	if authErr == nil {
		a.hub.RevokeSession(sess.ID)
	}
	return nil
}

func (a *OwnerAPI) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, ok := ownerSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var venuePayload *venueDTO
	if sess.VenueID != nil {
		v, err := a.venues.Get(r.Context(), *sess.VenueID)
		if err != nil && !errors.Is(err, venue.ErrNotFound) {
			a.writeInternalError(w, r, "load owner venue failed", err)
			return
		}
		if err == nil {
			venuePayload = toVenueDTO(v)
		}
	}

	writeJSON(w, http.StatusOK, sessionResponse{
		Owner: ownerDTO{
			ID:    sess.OwnerID.String(),
			Email: sess.Email,
		},
		Venue: venuePayload,
	})
}
