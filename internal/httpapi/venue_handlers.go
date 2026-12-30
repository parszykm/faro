package httpapi

import (
	"errors"
	"net/http"

	"github.com/parszykm/faro/internal/venue"
)

type createVenueRequest struct {
	Name string `json:"name"`
}

func (a *OwnerAPI) handleGetVenue(w http.ResponseWriter, r *http.Request) {
	sess, ok := ownerSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if sess.VenueID == nil {
		writeError(w, http.StatusNotFound, "venue not found")
		return
	}

	v, err := a.venues.Get(r.Context(), *sess.VenueID)
	if err != nil {
		if errors.Is(err, venue.ErrNotFound) {
			writeError(w, http.StatusNotFound, "venue not found")
			return
		}
		a.writeInternalError(w, r, "get venue failed", err)
		return
	}

	writeJSON(w, http.StatusOK, toVenueDTO(v))
}

func (a *OwnerAPI) handleCreateVenue(w http.ResponseWriter, r *http.Request) {
	sess, ok := ownerSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var req createVenueRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if sess.VenueID != nil {
		writeError(w, http.StatusConflict, "owner already has a venue")
		return
	}

	v, err := a.venues.Create(r.Context(), sess.OwnerID, req.Name)
	if err != nil {
		switch {
		case errors.Is(err, venue.ErrInvalidName):
			writeError(w, http.StatusBadRequest, "venue name must be 1 to 120 characters without control characters")
		case errors.Is(err, venue.ErrAlreadyExists):
			writeError(w, http.StatusConflict, "owner already has a venue")
		default:
			a.writeInternalError(w, r, "create venue failed", err)
		}
		return
	}

	writeJSON(w, http.StatusCreated, toVenueDTO(v))
}
