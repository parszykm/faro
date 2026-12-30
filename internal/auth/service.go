package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/parszykm/faro/internal/db"
)

const (
	// SessionSlidingTTL is the initial and extended lifetime of an active owner session.
	SessionSlidingTTL = 7 * 24 * time.Hour
	// SessionMaxTTL is the hard cap on an owner session regardless of activity.
	SessionMaxTTL = 30 * 24 * time.Hour
	// SessionTokenBytes is the entropy length of opaque session tokens before base64url encoding.
	SessionTokenBytes = 32

	sqlstateUniqueViolation = "23505"
)

// Domain sentinel errors.
var (
	ErrInvalidCredentials = errors.New("auth: invalid email or password")
	ErrUnauthenticated    = errors.New("auth: authentication required")
	ErrOwnerExists        = errors.New("auth: owner already exists")
	ErrOwnerNotFound      = errors.New("auth: owner not found")
)

// Owner represents a restaurant owner identity.
type Owner struct {
	ID    uuid.UUID
	Email string
}

// Session represents an authenticated owner session resolved from an opaque
// session cookie token.
type Session struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	Email     string
	VenueID   *db.VenueID
	ExpiresAt time.Time
	Refreshed bool
}

// QueryRower is satisfied by *pgx.Conn and pgx.Tx for operator CLI operations
// connected as app_migrator (never the runtime app_user pool).
type QueryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Service handles runtime owner login, session authentication, and logout over
// (*db.DB).WithoutVenue using the approved app_sys SECURITY DEFINER functions.
type Service struct {
	db     *db.DB
	hasher *Hasher
	now    func() time.Time
}

// Option configures Service.
type Option func(*Service)

// WithClock overrides the time source used when computing session expiries.
func WithClock(fn func() time.Time) Option {
	return func(s *Service) {
		if fn != nil {
			s.now = fn
		}
	}
}

// WithHasher overrides the Argon2id Hasher used by Service.
func WithHasher(h *Hasher) Option {
	return func(s *Service) {
		if h != nil {
			s.hasher = h
		}
	}
}

// NewService constructs a runtime auth Service.
func NewService(database *db.DB, opts ...Option) *Service {
	s := &Service{
		db:     database,
		hasher: defaultHasher,
		now:    time.Now,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Login authenticates an owner with email and password, creating a revocable
// sliding-TTL session and returning the raw opaque cookie token once.
func (s *Service) Login(ctx context.Context, email, password string) (string, Session, error) {
	// No stored password can exceed the limit. Reject before the lookup, so the
	// response time cannot reveal whether the account exists.
	if len(password) > MaxPasswordBytes {
		return "", Session{}, ErrInvalidCredentials
	}

	normalized, err := NormalizeEmail(email)
	if err != nil {
		if dummyErr := s.hasher.VerifyDummy(ctx, password); dummyErr != nil {
			return "", Session{}, dummyErr
		}
		return "", Session{}, ErrInvalidCredentials
	}

	var (
		ownerID      uuid.UUID
		dbEmail      string
		passwordHash string
		venueStr     *string
		found        bool
	)
	err = s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		scanErr := tx.QueryRow(ctx,
			"SELECT owner_id, email, password_hash, venue_id::text FROM app_sys.lookup_owner_by_email($1)",
			normalized,
		).Scan(&ownerID, &dbEmail, &passwordHash, &venueStr)
		if errors.Is(scanErr, pgx.ErrNoRows) {
			return nil
		}
		if scanErr != nil {
			return scanErr
		}
		found = true
		return nil
	})
	if err != nil {
		return "", Session{}, fmt.Errorf("auth: lookup owner: %w", err)
	}
	if !found {
		if dummyErr := s.hasher.VerifyDummy(ctx, password); dummyErr != nil {
			return "", Session{}, dummyErr
		}
		return "", Session{}, ErrInvalidCredentials
	}

	ok, err := s.hasher.Verify(ctx, password, passwordHash)
	if err != nil {
		return "", Session{}, fmt.Errorf("auth: verify password: %w", err)
	}
	if !ok {
		return "", Session{}, ErrInvalidCredentials
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		return "", Session{}, err
	}

	now := s.now().UTC()
	sessionID := uuid.New()
	expiresAt := now.Add(SessionSlidingTTL)
	absExpiresAt := now.Add(SessionMaxTTL)

	var created bool
	err = s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			"SELECT app_sys.create_owner_session($1, $2, $3, $4, $5, $6)",
			sessionID, ownerID, passwordHash, tokenHash, expiresAt, absExpiresAt,
		).Scan(&created)
	})
	if err != nil {
		return "", Session{}, fmt.Errorf("auth: create session: %w", err)
	}
	if !created {
		// The password was reset after it was verified above.
		return "", Session{}, ErrInvalidCredentials
	}

	venueID, err := parseOptionalVenueID(venueStr)
	if err != nil {
		return "", Session{}, err
	}

	return rawToken, Session{
		ID:        sessionID,
		OwnerID:   ownerID,
		Email:     dbEmail,
		VenueID:   venueID,
		ExpiresAt: expiresAt,
		Refreshed: false,
	}, nil
}

// Authenticate validates an opaque session token, returning the active session
// (with Refreshed=true when the database extended its sliding expiry).
func (s *Service) Authenticate(ctx context.Context, rawToken string) (Session, error) {
	tokenHash, ok := hashSessionToken(rawToken)
	if !ok {
		return Session{}, ErrUnauthenticated
	}

	var (
		sess     Session
		venueStr *string
		found    bool
	)
	err := s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		scanErr := tx.QueryRow(ctx,
			"SELECT session_id, owner_id, email, venue_id::text, expires_at, refreshed FROM app_sys.authenticate_owner_session($1)",
			tokenHash,
		).Scan(&sess.ID, &sess.OwnerID, &sess.Email, &venueStr, &sess.ExpiresAt, &sess.Refreshed)
		if errors.Is(scanErr, pgx.ErrNoRows) {
			return nil
		}
		if scanErr != nil {
			return scanErr
		}
		found = true
		return nil
	})
	if err != nil {
		return Session{}, fmt.Errorf("auth: authenticate session: %w", err)
	}
	if !found {
		return Session{}, ErrUnauthenticated
	}

	venueID, err := parseOptionalVenueID(venueStr)
	if err != nil {
		return Session{}, err
	}
	sess.VenueID = venueID
	return sess, nil
}

// Logout revokes the single session identified by rawToken. It is idempotent
// when rawToken is empty, malformed, or already revoked.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	tokenHash, ok := hashSessionToken(rawToken)
	if !ok {
		return nil
	}
	err := s.db.WithoutVenue(ctx, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, "SELECT app_sys.revoke_owner_session($1)", tokenHash)
		return execErr
	})
	if err != nil {
		return fmt.Errorf("auth: revoke session: %w", err)
	}
	return nil
}

// CreateOwner provisions a new owner account via app_sys.create_owner.
// q must be connected as app_migrator (app_user lacks EXECUTE privilege).
func CreateOwner(ctx context.Context, q QueryRower, email, password string) (uuid.UUID, error) {
	normalized, err := NormalizeEmail(email)
	if err != nil {
		return uuid.Nil, err
	}
	hash, err := HashPassword(ctx, password)
	if err != nil {
		return uuid.Nil, err
	}

	id := uuid.New()
	var got uuid.UUID
	err = q.QueryRow(ctx, "SELECT app_sys.create_owner($1, $2, $3)", id, normalized, hash).Scan(&got)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == sqlstateUniqueViolation {
			return uuid.Nil, ErrOwnerExists
		}
		return uuid.Nil, fmt.Errorf("auth: create owner: %w", err)
	}
	return got, nil
}

// ResetOwnerPassword replaces an owner's password hash and atomically revokes
// all active sessions via app_sys.reset_owner_password.
// q must be connected as app_migrator (app_user lacks EXECUTE privilege).
func ResetOwnerPassword(ctx context.Context, q QueryRower, email, newPassword string) error {
	normalized, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	hash, err := HashPassword(ctx, newPassword)
	if err != nil {
		return err
	}

	var updated bool
	err = q.QueryRow(ctx, "SELECT app_sys.reset_owner_password($1, $2)", normalized, hash).Scan(&updated)
	if err != nil {
		return fmt.Errorf("auth: reset owner password: %w", err)
	}
	if !updated {
		return ErrOwnerNotFound
	}
	return nil
}

func generateSessionToken() (rawToken string, tokenHash []byte, err error) {
	raw := make([]byte, SessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("auth: generate session token: %w", err)
	}
	sum := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(raw), sum[:], nil
}

func hashSessionToken(rawToken string) ([]byte, bool) {
	if rawToken == "" {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(rawToken)
	if err != nil || len(raw) != SessionTokenBytes {
		return nil, false
	}
	sum := sha256.Sum256(raw)
	return sum[:], true
}

func parseOptionalVenueID(s *string) (*db.VenueID, error) {
	if s == nil {
		return nil, nil
	}
	v, err := db.ParseVenueID(*s)
	if err != nil {
		return nil, fmt.Errorf("auth: parse session venue id: %w", err)
	}
	return &v, nil
}
