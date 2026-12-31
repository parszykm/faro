package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/parszykm/faro/internal/lamp"
)

type pairLampRequest struct {
	PairingCode string `json:"pairing_code"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type lampDTO struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	PairingCode string    `json:"pairing_code"`
	PairedAt    time.Time `json:"paired_at"`
	// ActiveCallAt is null while the lamp is idle.
	ActiveCallAt *time.Time `json:"active_call_at"`
}

type listLampsResponse struct {
	Lamps []lampDTO `json:"lamps"`
}

func toLampDTO(l lamp.Lamp) lampDTO {
	var activeCallAt *time.Time
	if l.ActiveCallAt != nil {
		t := jsTime(*l.ActiveCallAt)
		activeCallAt = &t
	}
	return lampDTO{
		ID:           l.ID.String(),
		Name:         l.Name,
		Description:  l.Description,
		PairingCode:  lamp.FormatPairingCode(l.PairingCode),
		PairedAt:     l.PairedAt.UTC(),
		ActiveCallAt: activeCallAt,
	}
}

func (a *OwnerAPI) handleListLamps(w http.ResponseWriter, r *http.Request) {
	sess, ok := ownerSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if sess.VenueID == nil {
		writeCodedError(w, http.StatusNotFound, "venue_not_found", "venue not found")
		return
	}

	lamps, err := a.lamps.List(r.Context(), *sess.VenueID)
	if err != nil {
		a.writeInternalError(w, r, "list lamps failed", err)
		return
	}

	out := make([]lampDTO, 0, len(lamps))
	for _, l := range lamps {
		out = append(out, toLampDTO(l))
	}
	writeJSON(w, http.StatusOK, listLampsResponse{Lamps: out})
}

func (a *OwnerAPI) handlePairLamp(w http.ResponseWriter, r *http.Request) {
	sess, ok := ownerSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var req pairLampRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	// Input validation runs before the failed-attempt limiter so malformed input
	// costs no attempt.
	code, err := lamp.NormalizePairingCode(req.PairingCode)
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_pairing_code", "pairing code must be 8 valid characters")
		return
	}
	name, err := lamp.NormalizeName(req.Name)
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_name", "table name must be 1 to 40 characters without control characters")
		return
	}
	description, err := lamp.NormalizeDescription(req.Description)
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_description", "description must be at most 200 characters without control characters")
		return
	}

	if sess.VenueID == nil {
		writeCodedError(w, http.StatusNotFound, "venue_not_found", "venue not found")
		return
	}

	// Reserve before the database call so parallel guesses cannot exceed the
	// burst; refund unless the outcome is unknown_code or paired_elsewhere.
	ownerKey := sess.OwnerID.String()
	if allowed, retryAfter := a.pairingLimiter.Reserve(ownerKey); !allowed {
		setRetryAfter(w, retryAfter)
		writeCodedError(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed pairing attempts, please try again later")
		return
	}

	paired, err := a.lamps.Pair(r.Context(), *sess.VenueID, code, name, description)
	if err != nil {
		var alreadyErr *lamp.AlreadyPairedError
		switch {
		case errors.Is(err, lamp.ErrUnknownCode):
			writeCodedError(w, http.StatusNotFound, "unknown_pairing_code", "pairing code not found")
		case errors.Is(err, lamp.ErrPairedElsewhere):
			writeCodedError(w, http.StatusConflict, "lamp_paired_elsewhere", "this lamp is already paired to another venue")
		case errors.As(err, &alreadyErr):
			a.pairingLimiter.Refund(ownerKey)
			writeLampError(w, http.StatusConflict, "lamp_already_paired", "this lamp is already paired in your venue", alreadyErr.CurrentName)
		case errors.Is(err, lamp.ErrNameTaken):
			a.pairingLimiter.Refund(ownerKey)
			writeCodedError(w, http.StatusConflict, "lamp_name_taken", "a lamp with this table name already exists")
		default:
			a.pairingLimiter.Refund(ownerKey)
			a.writeInternalError(w, r, "pair lamp failed", err)
		}
		return
	}

	a.pairingLimiter.Refund(ownerKey)
	writeJSON(w, http.StatusCreated, toLampDTO(paired))
}
