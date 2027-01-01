package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/realtime"
)

const (
	streamPingInterval    = 15 * time.Second
	streamWriteTimeout    = 10 * time.Second
	streamDBTimeout       = 10 * time.Second
	streamLimitRetryAfter = 5 * time.Second
)

type pingDTO struct {
	ServerTime time.Time `json:"server_time"`
}

// serveVenueStream streams the venue's queue as Server-Sent Events: a full
// "queue" event on connect and after every change, and a "ping" every 15 s
// that never touches the database.
//
// It subscribes before the first snapshot, so no change falls in between.
// recheck validates the session again before every snapshot: a revocation
// made just before the subscription, or by another process, sends no signal.
//
// The route must not use withRequestLimits, whose deadline would end the stream.
func (a *OwnerAPI) serveVenueStream(
	w http.ResponseWriter,
	r *http.Request,
	venueID db.VenueID,
	sessionID uuid.UUID,
	recheck func(context.Context) error,
	onReady func(),
) {
	updates, revoked, unsubscribe, err := a.hub.SubscribeSession(r.Context(), venueID, sessionID)
	if errors.Is(err, realtime.ErrStreamLimitReached) {
		setRetryAfter(w, streamLimitRetryAfter)
		writeError(w, http.StatusServiceUnavailable, "too many open streams")
		return
	}
	if err != nil {
		a.writeInternalError(w, r, "subscribe to venue failed", err)
		return
	}
	defer unsubscribe()

	snapshot := func() (any, error) {
		ctx, cancel := context.WithTimeout(r.Context(), streamDBTimeout)
		defer cancel()
		if err := recheck(ctx); err != nil {
			return nil, err
		}
		snap, err := a.queue.ListActive(ctx, venueID)
		if err != nil {
			return nil, err
		}
		return toQueueSnapshotDTO(snap), nil
	}
	first, err := snapshot()
	if isUnauthenticated(err) {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if err != nil {
		a.writeInternalError(w, r, "read first queue snapshot failed", err)
		return
	}
	if onReady != nil {
		onReady()
	}

	err = eventStream{
		updates:      updates,
		revoked:      revoked,
		stopping:     a.stopping,
		snapshot:     snapshot,
		pingInterval: streamPingInterval,
		writeTimeout: streamWriteTimeout,
	}.serve(w, r, first)
	if err != nil && !isUnauthenticated(err) && r.Context().Err() == nil {
		// The client reconnects and gets a full snapshot.
		a.logger.Warn("venue stream ended", "request_id", RequestID(r.Context()), "err", redactNetErr(err))
	}
}

// redactNetErr removes socket addresses from *net.OpError so client or proxy
// IP addresses never reach structured logs.
func redactNetErr(err error) error {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if opErr.Err != nil {
			return fmt.Errorf("%s: %w", opErr.Op, opErr.Err)
		}
		return errors.New(opErr.Op)
	}
	return err
}

func isUnauthenticated(err error) bool {
	return errors.Is(err, auth.ErrUnauthenticated) || errors.Is(err, barauth.ErrUnauthenticated)
}

// eventStream is the transport part of a venue stream.
type eventStream struct {
	updates  <-chan struct{}
	revoked  <-chan struct{}
	stopping <-chan struct{}
	snapshot func() (any, error)

	pingInterval time.Duration
	writeTimeout time.Duration
}

// serve writes events until the stream ends. It returns nil when the session
// was revoked, the server is stopping, or the client went away.
func (s eventStream) serve(w http.ResponseWriter, r *http.Request, first any) error {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	// net/http keeps the last write deadline on a reused connection, where it
	// would break a later, unrelated request from the proxy.
	h.Set("Connection", "close")

	rc := http.NewResponseController(w)
	// net/http still has to flush the end of the chunked body after we return.
	defer func() { _ = rc.SetWriteDeadline(time.Now().Add(s.writeTimeout)) }()

	// Every write has its own deadline, so a stalled client cannot hold the
	// stream, and an idle stream has none.
	send := func(event string, data any) error {
		payload, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if err := rc.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload); err != nil {
			return err
		}
		if err := rc.Flush(); err != nil {
			return err
		}
		return rc.SetWriteDeadline(time.Time{})
	}

	if err := send("queue", first); err != nil {
		return err
	}
	ticker := time.NewTicker(s.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.updates:
			snap, err := s.snapshot()
			if err != nil {
				return err
			}
			if err := send("queue", snap); err != nil {
				return err
			}
		case <-ticker.C:
			if err := send("ping", pingDTO{ServerTime: jsTime(time.Now())}); err != nil {
				return err
			}
		case <-s.revoked:
			return nil
		case <-s.stopping:
			return nil
		case <-r.Context().Done():
			return nil
		}
	}
}
