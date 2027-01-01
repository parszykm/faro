package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/lamp"
)

type createBarCodeRequest struct {
	Label string `json:"label"`
}

type barCodeDTO struct {
	Code      string    `json:"code"`
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expires_at"`
}

type barSessionDTO struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type listBarSessionsResponse struct {
	Sessions []barSessionDTO `json:"sessions"`
}

// ownerVenue returns the signed-in owner's session and venue, or writes 401 or
// 404 and returns false.
func ownerVenue(w http.ResponseWriter, r *http.Request) (auth.Session, db.VenueID, bool) {
	sess, ok := ownerSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return auth.Session{}, db.VenueID{}, false
	}
	if sess.VenueID == nil {
		writeCodedError(w, http.StatusNotFound, "venue_not_found", "venue not found")
		return auth.Session{}, db.VenueID{}, false
	}
	return sess, *sess.VenueID, true
}

func (a *OwnerAPI) handleCreateBarCode(w http.ResponseWriter, r *http.Request) {
	_, venueID, ok := ownerVenue(w, r)
	if !ok {
		return
	}
	var req createBarCodeRequest
	if r.ContentLength != 0 && !decodeJSON(w, r, &req) {
		return
	}
	code, err := a.barAccess.CreatePairingCode(r.Context(), venueID, req.Label)
	if errors.Is(err, barauth.ErrInvalidLabel) {
		writeCodedError(w, http.StatusBadRequest, "invalid_label", "label must be at most 40 characters without control characters")
		return
	}
	if err != nil {
		a.writeInternalError(w, r, "create bar pairing code failed", err)
		return
	}
	writeJSON(w, http.StatusCreated, barCodeDTO{
		Code:      lamp.FormatPairingCode(code.Code),
		Label:     code.Label,
		ExpiresAt: code.ExpiresAt.UTC(),
	})
}

func (a *OwnerAPI) handleListBarSessions(w http.ResponseWriter, r *http.Request) {
	_, venueID, ok := ownerVenue(w, r)
	if !ok {
		return
	}
	sessions, err := a.barAccess.ListSessions(r.Context(), venueID)
	if err != nil {
		a.writeInternalError(w, r, "list bar sessions failed", err)
		return
	}
	out := make([]barSessionDTO, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, barSessionDTO{
			ID:         s.ID.String(),
			Label:      s.Label,
			CreatedAt:  s.CreatedAt.UTC(),
			LastSeenAt: s.LastSeenAt.UTC(),
			ExpiresAt:  s.ExpiresAt.UTC(),
		})
	}
	writeJSON(w, http.StatusOK, listBarSessionsResponse{Sessions: out})
}

// The revocation handlers use a detached context, so an owner who closes the
// page at the wrong moment cannot leave a revoked session's stream open.

func (a *OwnerAPI) handleRevokeBarSession(w http.ResponseWriter, r *http.Request) {
	_, venueID, ok := ownerVenue(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_session_id", "session id must be a UUID")
		return
	}
	ctx, cancel := a.detachedContext(r)
	defer cancel()
	err = a.barAccess.RevokeSession(ctx, venueID, id)
	if errors.Is(err, barauth.ErrSessionNotFound) {
		// Do not signal the hub: the id may belong to another venue.
		writeCodedError(w, http.StatusNotFound, "session_not_found", "bar session not found")
		return
	}
	if err != nil {
		a.writeOpError(ctx, w, r, "revoke bar session failed", err)
		return
	}
	a.hub.RevokeSession(id)
	w.WriteHeader(http.StatusNoContent)
}

func (a *OwnerAPI) handleRevokeAllBarSessions(w http.ResponseWriter, r *http.Request) {
	_, venueID, ok := ownerVenue(w, r)
	if !ok {
		return
	}
	ctx, cancel := a.detachedContext(r)
	defer cancel()
	ids, err := a.barAccess.RevokeAllSessions(ctx, venueID)
	if err != nil {
		a.writeOpError(ctx, w, r, "revoke all bar sessions failed", err)
		return
	}
	a.hub.RevokeSessions(ids)
	w.WriteHeader(http.StatusNoContent)
}

// handleVenueStream sends the owner's live queue for the lamp status badges.
func (a *OwnerAPI) handleVenueStream(w http.ResponseWriter, r *http.Request) {
	sess, venueID, ok := ownerVenue(w, r)
	if !ok {
		return
	}
	cookie, err := r.Cookie(ownerSessionCookieName)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// See handleBarStream.
	var onReady func()
	if !sess.Refreshed {
		onReady = func() { a.setSessionCookie(w, cookie.Value, sess.ExpiresAt) }
	}
	a.serveVenueStream(w, r, venueID, sess.ID, func(ctx context.Context) error {
		_, err := a.auth.Authenticate(ctx, cookie.Value)
		return err
	}, onReady)
}
