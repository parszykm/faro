package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/queue"
)

const maxDeviceBodyBytes = 4 << 10 // 4 KiB

type deviceCallResponse struct {
	Status string `json:"status"`
}

// handleDeviceCall implements the lamp firmware contract: a Bearer device
// secret, an optional JSON body, and no cookies or CSRF check.
//
// The secret is hashed before it reaches any limiter, so limiter keys have a
// fixed size. Both limits apply before PostgreSQL is used.
func (a *OwnerAPI) handleDeviceCall(w http.ResponseWriter, r *http.Request) {
	ipKey := a.clientIP(r)

	secretHash, ok := deviceSecretHash(r)
	if !ok {
		if allowed, retryAfter := a.deviceLimiter.ReserveIPFailure(ipKey); !allowed {
			writeDeviceRateLimited(w, retryAfter)
			return
		}
		writeError(w, http.StatusUnauthorized, "unknown device")
		return
	}
	// Lamps in one restaurant share an IP, so one that already called
	// successfully is not subject to the limit on failed authentications.
	// Check the IP limit first for uncached secrets so a flood of random tokens
	// from an exhausted IP cannot evict real lamps from the per-lamp LRU or
	// spend CPU decoding request bodies.
	validated := a.deviceLimiter.IsValidated(secretHash)
	if !validated {
		if allowed, retryAfter := a.deviceLimiter.ReserveIPFailure(ipKey); !allowed {
			writeDeviceRateLimited(w, retryAfter)
			return
		}
	}
	if allowed, retryAfter := a.deviceLimiter.AllowDevice(secretHash); !allowed {
		if !validated {
			a.deviceLimiter.RefundIPFailure(ipKey)
		}
		writeDeviceRateLimited(w, retryAfter)
		return
	}
	pressedAgo, ok := decodeDeviceCall(w, r)
	if !ok {
		if !validated {
			a.deviceLimiter.RefundIPFailure(ipKey)
		}
		return
	}

	// A lamp may drop its connection right after sending. Finish the call
	// anyway: the guest pressed the button.
	ctx, cancel := a.detachedContext(r)
	defer cancel()

	dev, err := a.queue.AuthenticateDevice(ctx, secretHash[:])
	switch {
	case errors.Is(err, queue.ErrUnknownDevice):
		a.deviceLimiter.ForgetValidated(secretHash)
		writeError(w, http.StatusUnauthorized, "unknown device")
		return
	case errors.Is(err, queue.ErrUnpairedLamp):
		a.deviceLimiter.ForgetValidated(secretHash)
		writeError(w, http.StatusForbidden, "lamp is not paired")
		return
	}
	if !validated {
		// Neither success nor a server error is a failed authentication.
		a.deviceLimiter.RefundIPFailure(ipKey)
	}
	if err != nil {
		a.writeOpError(ctx, w, r, "authenticate device failed", err)
		return
	}
	a.deviceLimiter.MarkValidated(secretHash)

	created, err := a.queue.RegisterCall(ctx, dev, pressedAgo)
	if errors.Is(err, queue.ErrUnpairedLamp) {
		a.deviceLimiter.ForgetValidated(secretHash)
		writeError(w, http.StatusForbidden, "lamp is not paired")
		return
	}
	// After an error the commit may still have happened. The lamp's retry would
	// then be a duplicate and signal nothing, so signal now to be safe.
	if created || err != nil {
		if pubErr := a.hub.Publish(ctx, dev.VenueID); pubErr != nil {
			a.logger.Error("publish queue change failed", "request_id", RequestID(r.Context()), "err", pubErr)
		}
	}
	if err != nil {
		a.writeOpError(ctx, w, r, "register call failed", err)
		return
	}
	writeJSON(w, http.StatusAccepted, deviceCallResponse{Status: "accepted"})
}

// deviceSecretHash returns the hash of a well-formed Bearer device secret.
func deviceSecretHash(r *http.Request) (hash [32]byte, ok bool) {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return hash, false
	}
	sum, ok := lamp.HashDeviceSecret(token)
	if !ok {
		return hash, false
	}
	return [32]byte(sum), true
}

// decodeDeviceCall reads the optional body. Unlike decodeJSON it accepts an
// empty body and ignores unknown fields, so newer firmware that also sends
// telemetry never loses a call.
func decodeDeviceCall(w http.ResponseWriter, r *http.Request) (pressedAgo time.Duration, ok bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDeviceBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		switch {
		case errors.As(err, &maxErr):
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		case errors.Is(err, os.ErrDeadlineExceeded):
			w.Header().Set("Connection", "close")
			writeError(w, http.StatusRequestTimeout, "request body timed out")
		default:
			writeError(w, http.StatusBadRequest, "invalid request body")
		}
		return 0, false
	}
	// See decodeJSON: the deadline must not expire while the handler works.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})

	if len(bytes.TrimSpace(body)) == 0 {
		return 0, true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusBadRequest, "content type must be application/json")
		return 0, false
	}
	var req struct {
		PressedMsAgo json.RawMessage `json:"pressed_ms_ago"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return 0, false
	}
	if len(req.PressedMsAgo) == 0 || string(req.PressedMsAgo) == "null" {
		return 0, true
	}
	// Out of range, ParseInt still returns the nearest int64, which is clamped
	// like any other integer.
	ms, err := strconv.ParseInt(string(req.PressedMsAgo), 10, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		writeError(w, http.StatusBadRequest, "pressed_ms_ago must be an integer")
		return 0, false
	}
	ms = min(max(ms, 0), queue.MaxPressedAgo.Milliseconds())
	return time.Duration(ms) * time.Millisecond, true
}

func writeDeviceRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	setRetryAfter(w, retryAfter)
	writeError(w, http.StatusTooManyRequests, "too many requests")
}

// detachedContext keeps the request's values and time limit, but not its
// cancellation when the client disconnects.
func (a *OwnerAPI) detachedContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), a.requestTimeout)
}
