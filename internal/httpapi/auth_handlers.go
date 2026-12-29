package httpapi

import (
	"errors"
	"math"
	"net/http"
	"strconv"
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

	limitEmail := strings.ToLower(strings.TrimSpace(req.Email))
	if ok, retryAfter := a.limiter.Allow(a.clientIP(r), limitEmail); !ok {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, "too many login attempts, please try again later")
		return
	}

	rawToken, sess, err := a.auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeError(w, http.StatusUnauthorized, "invalid email or password")
			return
		}
		a.logger.Error("owner login failed",
			"request_id", RequestID(r.Context()),
			"err", err,
		)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	// Revoke any previous session carried by the request cookie (best effort)
	// so re-login never orphans old session rows.
	if prev, err := r.Cookie(ownerSessionCookieName); err == nil && prev.Value != "" {
		_ = a.auth.Logout(r.Context(), prev.Value)
	}

	var venuePayload *venueDTO
	if sess.VenueID != nil {
		v, err := a.venues.Get(r.Context(), *sess.VenueID)
		if err != nil && !errors.Is(err, venue.ErrNotFound) {
			a.logger.Error("load owner venue on login failed",
				"request_id", RequestID(r.Context()),
				"err", err,
			)
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if err == nil {
			venuePayload = toVenueDTO(v)
		}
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
		if err := a.auth.Logout(r.Context(), cookie.Value); err != nil {
			a.logger.Error("revoke owner session failed",
				"request_id", RequestID(r.Context()),
				"err", err,
			)
		}
	}
	a.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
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
			a.logger.Error("load owner venue failed",
				"request_id", RequestID(r.Context()),
				"err", err,
			)
			writeError(w, http.StatusInternalServerError, "internal server error")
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
