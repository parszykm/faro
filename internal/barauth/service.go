// Package barauth manages bar-tablet access: short-lived one-time pairing
// codes and the long-lived, revocable sessions they are exchanged for (S-03).
package barauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/lamp"
)

const (
	// PairingCodeTTL is how long an unused bar pairing code stays valid.
	PairingCodeTTL = 10 * time.Minute
	// SessionSlidingTTL is the initial lifetime of a bar session.
	// app_sys.authenticate_bar_session extends it by the same 30 days.
	SessionSlidingTTL = 30 * 24 * time.Hour
	// SessionMaxTTL is the hard cap on a bar session regardless of activity.
	SessionMaxTTL = 90 * 24 * time.Hour
	// SessionTokenBytes is the entropy of a session token before encoding.
	SessionTokenBytes = 32

	maxLabelRunes = 40
)

// Domain sentinel errors.
var (
	ErrInvalidCode           = errors.New("barauth: invalid pairing code")
	ErrInvalidLabel          = errors.New("barauth: label must be at most 40 characters without control characters")
	ErrCodeNotFoundOrExpired = errors.New("barauth: pairing code not found or expired")
	ErrUnauthenticated       = errors.New("barauth: authentication required")
	ErrSessionNotFound       = errors.New("barauth: session not found")
)

// PairingCode is a newly created one-time code. Code is shown once and only
// its hash is stored.
type PairingCode struct {
	Code      string // canonical 8-character Crockford base32 code
	Label     string // empty when absent
	ExpiresAt time.Time
}

// Session is an authenticated bar-tablet session.
type Session struct {
	ID        uuid.UUID
	VenueID   db.VenueID
	VenueName string
	Label     string // empty when absent
	ExpiresAt time.Time
	Refreshed bool
}

// RawSession is a newly created session with its cookie token, which is
// returned only here.
type RawSession struct {
	Token   string
	Session Session
}

// SessionInfo describes a session to the venue's owner.
type SessionInfo struct {
	ID         uuid.UUID
	Label      string // empty when absent
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

// Service implements bar pairing and session management.
type Service struct {
	db  *db.DB
	now func() time.Time
}

// Option configures Service.
type Option func(*Service)

// WithClock overrides the time source used when computing expiries.
func WithClock(fn func() time.Time) Option {
	return func(s *Service) {
		if fn != nil {
			s.now = fn
		}
	}
}

// NewService constructs a bar access Service.
func NewService(database *db.DB, opts ...Option) *Service {
	s := &Service{db: database, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// NormalizeLabel cleans an optional session label with the same rules as lamp
// texts. Input with nothing visible in it returns "" (no label).
func NormalizeLabel(raw string) (string, error) {
	label, err := lamp.NormalizeDescription(raw)
	if err != nil || utf8.RuneCountInString(label) > maxLabelRunes {
		return "", ErrInvalidLabel
	}
	return label, nil
}

// CreatePairingCode creates a one-time code for venueID, replacing the venue's
// previous unused code.
func (s *Service) CreatePairingCode(ctx context.Context, venueID db.VenueID, rawLabel string) (PairingCode, error) {
	label, err := NormalizeLabel(rawLabel)
	if err != nil {
		return PairingCode{}, err
	}
	code, err := lamp.GeneratePairingCode()
	if err != nil {
		return PairingCode{}, fmt.Errorf("barauth: create pairing code: %w", err)
	}
	var labelArg *string
	if label != "" {
		labelArg = &label
	}
	expiresAt := s.now().UTC().Add(PairingCodeTTL)
	err = s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SELECT app_sys.create_bar_pairing_code($1, $2, $3, $4)",
			uuid.New(), hashCode(code), labelArg, expiresAt)
		return err
	})
	if err != nil {
		return PairingCode{}, fmt.Errorf("barauth: create pairing code: %w", err)
	}
	return PairingCode{Code: code, Label: label, ExpiresAt: expiresAt}, nil
}

// ExchangePairingCode consumes a pairing code and creates a bar session. A
// code works exactly once, even under concurrent requests.
func (s *Service) ExchangePairingCode(ctx context.Context, rawCode string) (RawSession, error) {
	code, err := lamp.NormalizePairingCode(rawCode)
	if err != nil {
		return RawSession{}, ErrInvalidCode
	}
	raw := make([]byte, SessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return RawSession{}, fmt.Errorf("barauth: generate session token: %w", err)
	}
	tokenHash := sha256.Sum256(raw)

	now := s.now().UTC()
	sess := Session{ID: uuid.New(), ExpiresAt: now.Add(SessionSlidingTTL)}
	var (
		venueStr string
		label    *string
	)
	err = s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			"SELECT venue_id::text, venue_name, label FROM app_sys.exchange_bar_pairing_code($1, $2, $3, $4, $5)",
			hashCode(code), sess.ID, tokenHash[:], sess.ExpiresAt, now.Add(SessionMaxTTL),
		).Scan(&venueStr, &sess.VenueName, &label)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return RawSession{}, ErrCodeNotFoundOrExpired
	}
	if err != nil {
		return RawSession{}, fmt.Errorf("barauth: exchange pairing code: %w", err)
	}
	if err := sess.setVenueAndLabel(venueStr, label); err != nil {
		return RawSession{}, err
	}
	return RawSession{Token: base64.RawURLEncoding.EncodeToString(raw), Session: sess}, nil
}

// Authenticate resolves a session cookie token. Refreshed is true when the
// database extended the session's sliding expiry.
func (s *Service) Authenticate(ctx context.Context, rawToken string) (Session, error) {
	raw, err := base64.RawURLEncoding.DecodeString(rawToken)
	if err != nil || len(raw) != SessionTokenBytes {
		return Session{}, ErrUnauthenticated
	}
	tokenHash := sha256.Sum256(raw)

	var (
		sess     Session
		venueStr string
		label    *string
	)
	err = s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			"SELECT session_id, venue_id::text, venue_name, label, expires_at, refreshed FROM app_sys.authenticate_bar_session($1)",
			tokenHash[:],
		).Scan(&sess.ID, &venueStr, &sess.VenueName, &label, &sess.ExpiresAt, &sess.Refreshed)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrUnauthenticated
	}
	if err != nil {
		return Session{}, fmt.Errorf("barauth: authenticate session: %w", err)
	}
	if err := sess.setVenueAndLabel(venueStr, label); err != nil {
		return Session{}, err
	}
	return sess, nil
}

// ListSessions returns the venue's unexpired sessions, newest first, or an
// empty slice when there are none.
func (s *Service) ListSessions(ctx context.Context, venueID db.VenueID) ([]SessionInfo, error) {
	sessions := make([]SessionInfo, 0)
	err := s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, COALESCE(label, ''), created_at, last_seen_at, expires_at
			  FROM public.bar_sessions
			 WHERE expires_at > now()
			 ORDER BY created_at DESC, id DESC`)
		if err != nil {
			return err
		}
		var info SessionInfo
		_, err = pgx.ForEachRow(rows, []any{&info.ID, &info.Label, &info.CreatedAt, &info.LastSeenAt, &info.ExpiresAt}, func() error {
			sessions = append(sessions, info)
			return nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("barauth: list sessions: %w", err)
	}
	return sessions, nil
}

// RevokeSession deletes one of the venue's sessions. The caller must close the
// session's open streams after it returns nil.
func (s *Service) RevokeSession(ctx context.Context, venueID db.VenueID, sessionID uuid.UUID) error {
	var deleted int64
	err := s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM public.bar_sessions WHERE id = $1", sessionID)
		deleted = tag.RowsAffected()
		return err
	})
	if err != nil {
		return fmt.Errorf("barauth: revoke session: %w", err)
	}
	if deleted == 0 {
		return ErrSessionNotFound
	}
	return nil
}

// RevokeAllSessions deletes every session of the venue and returns their ids,
// so the caller can close their open streams.
func (s *Service) RevokeAllSessions(ctx context.Context, venueID db.VenueID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		// Row level security limits the DELETE to the current venue.
		rows, err := tx.Query(ctx, "DELETE FROM public.bar_sessions RETURNING id")
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("barauth: revoke all sessions: %w", err)
	}
	return ids, nil
}

func (s *Session) setVenueAndLabel(venueStr string, label *string) error {
	venueID, err := db.ParseVenueID(venueStr)
	if err != nil {
		return fmt.Errorf("barauth: parse session venue id: %w", err)
	}
	s.VenueID = venueID
	if label != nil {
		s.Label = *label
	}
	return nil
}

func hashCode(canonical string) []byte {
	sum := sha256.Sum256([]byte(canonical))
	return sum[:]
}
