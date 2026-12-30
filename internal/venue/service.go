// Package venue manages isolated restaurant venues (1 venue per owner in MVP)
// strictly through (*db.DB).WithVenue.
package venue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/parszykm/faro/internal/db"
)

const (
	minNameRunes            = 1
	maxNameRunes            = 120
	sqlstateUniqueViolation = "23505"
)

// Domain sentinel errors.
var (
	ErrInvalidName   = errors.New("venue: name must be 1 to 120 characters without control characters")
	ErrAlreadyExists = errors.New("venue: owner already has a venue")
	ErrNotFound      = errors.New("venue: not found")
)

// Venue represents a single isolated restaurant venue.
type Venue struct {
	ID        db.VenueID
	Name      string
	CreatedAt time.Time
}

// Service performs tenant-scoped venue creation and retrieval.
type Service struct {
	db *db.DB
}

// NewService constructs a venue Service.
func NewService(database *db.DB) *Service {
	return &Service{db: database}
}

// NormalizeName trims surrounding whitespace, validates the 1..120 rune bound,
// and rejects control characters (PostgreSQL text cannot store NUL).
func NormalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < minNameRunes || n > maxNameRunes {
		return "", ErrInvalidName
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInvalidName
	}
	return name, nil
}

// Create creates the single isolated venue for ownerID inside WithVenue.
// Duplicate venue names across different owners are allowed; creating a second
// venue for the same owner fails with ErrAlreadyExists.
func (s *Service) Create(ctx context.Context, ownerID uuid.UUID, rawName string) (Venue, error) {
	if ownerID == uuid.Nil {
		return Venue{}, errors.New("venue: owner id is required")
	}
	name, err := NormalizeName(rawName)
	if err != nil {
		return Venue{}, err
	}

	venueID := db.NewVenueID()
	var (
		gotID     string
		gotName   string
		createdAt time.Time
	)
	err = s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			"INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, $3) RETURNING id::text, name, created_at",
			venueID, ownerID, name,
		).Scan(&gotID, &gotName, &createdAt)
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == sqlstateUniqueViolation {
			return Venue{}, ErrAlreadyExists
		}
		return Venue{}, fmt.Errorf("venue: create: %w", err)
	}

	parsedID, err := db.ParseVenueID(gotID)
	if err != nil {
		return Venue{}, fmt.Errorf("venue: parse created id: %w", err)
	}
	return Venue{
		ID:        parsedID,
		Name:      gotName,
		CreatedAt: createdAt,
	}, nil
}

// Get loads the venue identified by venueID strictly inside WithVenue.
func (s *Service) Get(ctx context.Context, venueID db.VenueID) (Venue, error) {
	var (
		gotID     string
		gotName   string
		createdAt time.Time
	)
	err := s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			"SELECT id::text, name, created_at FROM public.venues WHERE id = $1",
			venueID,
		).Scan(&gotID, &gotName, &createdAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Venue{}, ErrNotFound
		}
		return Venue{}, fmt.Errorf("venue: get: %w", err)
	}

	parsedID, err := db.ParseVenueID(gotID)
	if err != nil {
		return Venue{}, fmt.Errorf("venue: parse id: %w", err)
	}
	return Venue{
		ID:        parsedID,
		Name:      gotName,
		CreatedAt: createdAt,
	}, nil
}
