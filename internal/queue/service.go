// Package queue implements the live strict-FIFO call queue: device
// authentication, call registration with deduplication, and queue snapshots
// (S-03).
package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/parszykm/faro/internal/db"
)

const (
	// DefaultEscalationThreshold is the wait after which a call is urgent.
	DefaultEscalationThreshold = 5 * time.Minute
	// MaxPressedAgo bounds how far a lamp can backdate its own call.
	MaxPressedAgo = 30 * time.Second

	sqlstateForeignKeyViolation = "23503"
)

// Domain sentinel errors.
var (
	ErrUnknownDevice = errors.New("queue: unknown device")
	ErrUnpairedLamp  = errors.New("queue: lamp is not paired to a venue")
)

// DeviceIdentity is a paired lamp resolved from its device secret.
type DeviceIdentity struct {
	LampID  uuid.UUID
	VenueID db.VenueID
}

// ActiveCall is one waiting table.
type ActiveCall struct {
	ID          uuid.UUID
	LampID      uuid.UUID
	TableName   string
	Description string // empty when absent
	CalledAt    time.Time
}

// Snapshot is a venue's complete queue in FIFO order.
type Snapshot struct {
	ServerTime                 time.Time
	EscalationThresholdSeconds int
	Calls                      []ActiveCall
}

// Service registers and lists calls.
type Service struct {
	db         *db.DB
	escalation time.Duration
}

// Option configures Service.
type Option func(*Service)

// WithEscalationThreshold overrides DefaultEscalationThreshold. Values <= 0
// keep the default.
func WithEscalationThreshold(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.escalation = d
		}
	}
}

// NewService constructs a queue Service.
func NewService(database *db.DB, opts ...Option) *Service {
	s := &Service{db: database, escalation: DefaultEscalationThreshold}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// AuthenticateDevice resolves the SHA-256 hash of a device secret. It returns
// ErrUnknownDevice or ErrUnpairedLamp when the lamp may not call.
func (s *Service) AuthenticateDevice(ctx context.Context, secretHash []byte) (DeviceIdentity, error) {
	var (
		dev      DeviceIdentity
		venueStr *string
	)
	err := s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			"SELECT lamp_id, venue_id::text FROM app_sys.authenticate_device($1)", secretHash,
		).Scan(&dev.LampID, &venueStr)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return DeviceIdentity{}, ErrUnknownDevice
	}
	if err != nil {
		return DeviceIdentity{}, fmt.Errorf("queue: authenticate device: %w", err)
	}
	if venueStr == nil {
		return DeviceIdentity{}, ErrUnpairedLamp
	}
	dev.VenueID, err = db.ParseVenueID(*venueStr)
	if err != nil {
		return DeviceIdentity{}, fmt.Errorf("queue: parse device venue id: %w", err)
	}
	return dev, nil
}

// RegisterCall adds the lamp to its venue's queue, backdated by pressedAgo
// (clamped to 0..MaxPressedAgo). It reports false without an error when the
// lamp is already waiting, or when the press is a late retry of a call that
// was dismissed after it.
//
// The call is committed when RegisterCall returns. It does not signal the
// queue change: the caller must publish after a true result, never earlier.
func (s *Service) RegisterCall(ctx context.Context, dev DeviceIdentity, pressedAgo time.Duration) (created bool, err error) {
	pressedAgo = min(max(pressedAgo, 0), MaxPressedAgo)

	err = s.db.WithVenue(ctx, dev.VenueID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO public.active_calls (id, venue_id, lamp_id, called_at)
			SELECT $1::uuid, $2::uuid, $3::uuid, p.called_at
			  FROM (SELECT now() - $4::bigint * INTERVAL '1 millisecond' AS called_at) AS p
			 WHERE NOT EXISTS (
			       SELECT 1
			         FROM public.active_calls AS d
			        WHERE d.lamp_id = $3::uuid
			          AND d.dismissed_at IS NOT NULL
			          AND d.dismissed_at >= p.called_at)
			ON CONFLICT (lamp_id) WHERE dismissed_at IS NULL DO NOTHING`,
			uuid.New(), dev.VenueID, dev.LampID, pressedAgo.Milliseconds())
		created = err == nil && tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == sqlstateForeignKeyViolation {
			// Unpaired between authentication and this insert.
			return false, ErrUnpairedLamp
		}
		return false, fmt.Errorf("queue: register call: %w", err)
	}
	return created, nil
}

// ListActive returns the venue's waiting calls in strict FIFO order.
func (s *Service) ListActive(ctx context.Context, venueID db.VenueID) (Snapshot, error) {
	snap := Snapshot{
		EscalationThresholdSeconds: int(s.escalation / time.Second),
		Calls:                      make([]ActiveCall, 0),
	}
	err := s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT now()").Scan(&snap.ServerTime); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT c.id, l.id, l.name, COALESCE(l.description, ''), c.called_at
			  FROM public.active_calls AS c
			  JOIN public.lamps AS l ON l.id = c.lamp_id
			 WHERE c.dismissed_at IS NULL
			 ORDER BY c.called_at ASC, c.created_at ASC, c.id ASC`)
		if err != nil {
			return err
		}
		var call ActiveCall
		_, err = pgx.ForEachRow(rows, []any{&call.ID, &call.LampID, &call.TableName, &call.Description, &call.CalledAt}, func() error {
			snap.Calls = append(snap.Calls, call)
			return nil
		})
		return err
	})
	if err != nil {
		return Snapshot{}, fmt.Errorf("queue: list active calls: %w", err)
	}
	return snap, nil
}
