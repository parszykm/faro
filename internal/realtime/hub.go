package realtime

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/parszykm/faro/internal/db"
)

// Default stream limits.
const (
	DefaultMaxPerVenue = 20
	DefaultMaxGlobal   = 200
)

// HubConfig configures Hub. Values <= 0 use defaults.
type HubConfig struct {
	MaxPerVenue int
	MaxGlobal   int
}

// Hub is the in-memory EventBroker for a single server process. It also closes
// the streams of revoked sessions, which works only within this process.
type Hub struct {
	maxPerVenue int
	maxGlobal   int

	mu       sync.Mutex
	total    int
	venues   map[db.VenueID]map[*subscriber]struct{}
	sessions map[uuid.UUID]map[*subscriber]struct{}
}

var _ EventBroker = (*Hub)(nil)

type subscriber struct {
	updates chan struct{} // buffer of 1, so bursts coalesce
	revoked chan struct{} // closed once, on revocation
}

// NewHub constructs a Hub.
func NewHub(cfg HubConfig) *Hub {
	if cfg.MaxPerVenue <= 0 {
		cfg.MaxPerVenue = DefaultMaxPerVenue
	}
	if cfg.MaxGlobal <= 0 {
		cfg.MaxGlobal = DefaultMaxGlobal
	}
	return &Hub{
		maxPerVenue: cfg.MaxPerVenue,
		maxGlobal:   cfg.MaxGlobal,
		venues:      make(map[db.VenueID]map[*subscriber]struct{}),
		sessions:    make(map[uuid.UUID]map[*subscriber]struct{}),
	}
}

// Publish never blocks: a subscriber that has not consumed its previous signal
// already has a re-read pending. It ignores ctx, because the change is
// committed and must be signalled even if the request that made it is gone.
func (h *Hub) Publish(_ context.Context, venue db.VenueID) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.venues[venue] {
		select {
		case sub.updates <- struct{}{}:
		default:
		}
	}
	return nil
}

// Subscribe implements EventBroker for a stream without a revocable session.
func (h *Hub) Subscribe(ctx context.Context, venue db.VenueID) (<-chan struct{}, func(), error) {
	updates, _, unsub, err := h.SubscribeSession(ctx, venue, uuid.Nil)
	return updates, unsub, err
}

// SubscribeSession subscribes a stream that belongs to sessionID. The revoked
// channel closes when the session is revoked. A revoked stream still counts
// towards the limits until it calls unsub.
//
// A revocation that happens before this call is not seen, so the caller must
// check the session again after subscribing.
func (h *Hub) SubscribeSession(ctx context.Context, venue db.VenueID, sessionID uuid.UUID) (updates <-chan struct{}, revoked <-chan struct{}, unsub func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	if venue.IsZero() {
		return nil, nil, nil, db.ErrNoVenue
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.total >= h.maxGlobal || len(h.venues[venue]) >= h.maxPerVenue {
		return nil, nil, nil, ErrStreamLimitReached
	}

	sub := &subscriber{
		updates: make(chan struct{}, 1),
		revoked: make(chan struct{}),
	}
	h.total++
	add(h.venues, venue, sub)
	if sessionID != uuid.Nil {
		add(h.sessions, sessionID, sub)
	}

	return sub.updates, sub.revoked, sync.OnceFunc(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.total--
		remove(h.venues, venue, sub)
		remove(h.sessions, sessionID, sub)
	}), nil
}

// RevokeSession closes every open stream of sessionID. Call it only after the
// revocation is committed.
func (h *Hub) RevokeSession(sessionID uuid.UUID) {
	h.RevokeSessions([]uuid.UUID{sessionID})
}

// RevokeSessions closes every open stream of the given sessions.
func (h *Hub) RevokeSessions(sessionIDs []uuid.UUID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range sessionIDs {
		for sub := range h.sessions[id] {
			close(sub.revoked)
		}
		// Leaving the index guarantees that no channel is closed twice.
		delete(h.sessions, id)
	}
}

func add[K comparable](index map[K]map[*subscriber]struct{}, key K, sub *subscriber) {
	if index[key] == nil {
		index[key] = make(map[*subscriber]struct{})
	}
	index[key][sub] = struct{}{}
}

func remove[K comparable](index map[K]map[*subscriber]struct{}, key K, sub *subscriber) {
	delete(index[key], sub)
	if len(index[key]) == 0 {
		delete(index, key)
	}
}
