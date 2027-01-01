// Package realtime signals live queue changes to open event streams (S-03).
package realtime

import (
	"context"
	"errors"

	"github.com/parszykm/faro/internal/db"
)

// ErrStreamLimitReached means the venue or the whole process already has its
// maximum number of open streams.
var ErrStreamLimitReached = errors.New("realtime: stream limit reached")

// EventBroker carries "this venue's queue changed" signals. Signals hold no
// data: subscribers re-read the full queue from the database.
type EventBroker interface {
	// Publish signals that the venue's queue changed. Call it only after the
	// change is committed.
	Publish(ctx context.Context, venue db.VenueID) error
	// Subscribe returns a coalescing signal channel and an idempotent
	// unsubscribe function. The channel is never closed.
	Subscribe(ctx context.Context, venue db.VenueID) (<-chan struct{}, func(), error)
}
