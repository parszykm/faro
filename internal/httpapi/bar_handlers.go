package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/queue"
)

type barPairRequest struct {
	PairingCode string `json:"pairing_code"`
}

type barVenueDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type barPairSessionDTO struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expires_at"`
}

type barPairResponse struct {
	Venue   barVenueDTO       `json:"venue"`
	Session barPairSessionDTO `json:"session"`
}

type queueCallDTO struct {
	ID          string    `json:"id"`
	LampID      string    `json:"lamp_id"`
	TableName   string    `json:"table_name"`
	Description string    `json:"description"`
	CalledAt    time.Time `json:"called_at"`
}

// queueSnapshotDTO is also the payload of the "queue" stream event.
type queueSnapshotDTO struct {
	ServerTime                 time.Time      `json:"server_time"`
	EscalationThresholdSeconds int            `json:"escalation_threshold_seconds"`
	Calls                      []queueCallDTO `json:"calls"`
}

type barQueueResponse struct {
	Venue barVenueDTO `json:"venue"`
	queueSnapshotDTO
}

func toBarVenueDTO(s barauth.Session) barVenueDTO {
	return barVenueDTO{ID: s.VenueID.String(), Name: s.VenueName}
}

func toQueueSnapshotDTO(s queue.Snapshot) queueSnapshotDTO {
	calls := make([]queueCallDTO, 0, len(s.Calls))
	for _, c := range s.Calls {
		calls = append(calls, queueCallDTO{
			ID:          c.ID.String(),
			LampID:      c.LampID.String(),
			TableName:   c.TableName,
			Description: c.Description,
			CalledAt:    jsTime(c.CalledAt),
		})
	}
	return queueSnapshotDTO{
		ServerTime:                 jsTime(s.ServerTime),
		EscalationThresholdSeconds: s.EscalationThresholdSeconds,
		Calls:                      calls,
	}
}

// jsTime limits t to the millisecond precision that JavaScript dates specify.
func jsTime(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func (a *OwnerAPI) handleBarPair(w http.ResponseWriter, r *http.Request) {
	var req barPairRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// Malformed input is not a guess, so it costs no attempt.
	code, err := lamp.NormalizePairingCode(req.PairingCode)
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, "invalid_pairing_code", "pairing code must be 8 valid characters")
		return
	}

	ipKey := a.clientIP(r)
	if allowed, retryAfter := a.barPairingLimiter.Reserve(ipKey); !allowed {
		setRetryAfter(w, retryAfter)
		writeCodedError(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed pairing attempts, please try again later")
		return
	}
	raw, err := a.barAccess.ExchangePairingCode(r.Context(), code)
	if errors.Is(err, barauth.ErrCodeNotFoundOrExpired) {
		writeCodedError(w, http.StatusNotFound, "invalid_or_expired_code", "pairing code is invalid or has expired")
		return
	}
	a.barPairingLimiter.Refund(ipKey)
	if err != nil {
		a.writeInternalError(w, r, "exchange bar pairing code failed", err)
		return
	}

	a.setBarSessionCookie(w, raw.Token, raw.Session.ExpiresAt)
	writeJSON(w, http.StatusOK, barPairResponse{
		Venue: toBarVenueDTO(raw.Session),
		Session: barPairSessionDTO{
			ID:        raw.Session.ID.String(),
			Label:     raw.Session.Label,
			ExpiresAt: raw.Session.ExpiresAt.UTC(),
		},
	})
}

func (a *OwnerAPI) handleBarQueue(w http.ResponseWriter, r *http.Request) {
	sess, ok := barSessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	snap, err := a.queue.ListActive(r.Context(), sess.VenueID)
	if err != nil {
		a.writeInternalError(w, r, "list bar queue failed", err)
		return
	}
	writeJSON(w, http.StatusOK, barQueueResponse{
		Venue:            toBarVenueDTO(sess),
		queueSnapshotDTO: toQueueSnapshotDTO(snap),
	})
}

func (a *OwnerAPI) handleBarStream(w http.ResponseWriter, r *http.Request) {
	sess, ok := barSessionFromContext(r.Context())
	cookie, err := r.Cookie(barSessionCookieName)
	if !ok || err != nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// Session checks inside a stream can use up the hourly refresh without
	// being able to send a cookie, so renew it once the stream is ready.
	var onReady func()
	if !sess.Refreshed {
		onReady = func() { a.setBarSessionCookie(w, cookie.Value, sess.ExpiresAt) }
	}
	a.serveVenueStream(w, r, sess.VenueID, sess.ID, func(ctx context.Context) error {
		_, err := a.barAccess.Authenticate(ctx, cookie.Value)
		return err
	}, onReady)
}
