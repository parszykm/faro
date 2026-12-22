package db

import (
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrNoVenue is returned when tenant-scoped work is attempted without a
// venue. It is a programming error, never an "empty result".
var ErrNoVenue = errors.New("db: venue id is required")

// VenueID identifies a tenant. Its zero value means "no venue" and is
// rejected by WithVenue and by Value, so a missing tenant fails loudly
// instead of silently matching nothing.
type VenueID struct {
	u uuid.UUID
}

// NewVenueID returns a fresh random venue identifier.
func NewVenueID() VenueID {
	return VenueID{u: uuid.New()}
}

// ParseVenueID parses a UUID string. Malformed input and the nil UUID are
// rejected; the nil UUID error wraps ErrNoVenue.
func ParseVenueID(s string) (VenueID, error) {
	u, err := uuid.Parse(s)
	if err != nil {
		return VenueID{}, fmt.Errorf("db: parse venue id: %w", err)
	}
	if u == uuid.Nil {
		return VenueID{}, fmt.Errorf("db: parse venue id: nil uuid: %w", ErrNoVenue)
	}
	return VenueID{u: u}, nil
}

// IsZero reports whether v is the zero value ("no venue").
func (v VenueID) IsZero() bool {
	return v.u == uuid.Nil
}

// String returns the canonical lowercase UUID form.
func (v VenueID) String() string {
	return v.u.String()
}

// Value lets a VenueID be passed directly as a query argument. A zero
// VenueID cannot be encoded.
func (v VenueID) Value() (driver.Value, error) {
	if v.IsZero() {
		return nil, ErrNoVenue
	}
	return v.u.String(), nil
}
