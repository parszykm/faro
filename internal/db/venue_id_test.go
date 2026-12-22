package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/db"
)

func TestParseVenueID(t *testing.T) {
	const valid = "6f1c2a9e-3b4d-4e5f-8a7b-1c2d3e4f5a6b"

	tests := []struct {
		name       string
		in         string
		wantErr    bool
		wantNoVen  bool
		wantString string
	}{
		{name: "valid round-trip", in: valid, wantString: valid},
		{name: "uppercase normalised", in: "6F1C2A9E-3B4D-4E5F-8A7B-1C2D3E4F5A6B", wantString: valid},
		{name: "nil uuid rejected", in: "00000000-0000-0000-0000-000000000000", wantErr: true, wantNoVen: true},
		{name: "empty string rejected", in: "", wantErr: true},
		{name: "garbage rejected", in: "not-a-uuid", wantErr: true},
		{name: "truncated rejected", in: valid[:35], wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := db.ParseVenueID(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseVenueID(%q) = %v, want error", tt.in, got)
				}
				if !got.IsZero() {
					t.Errorf("ParseVenueID(%q) returned non-zero id on error", tt.in)
				}
				if errors.Is(err, db.ErrNoVenue) != tt.wantNoVen {
					t.Errorf("errors.Is(err, ErrNoVenue) = %v, want %v (err: %v)", !tt.wantNoVen, tt.wantNoVen, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseVenueID(%q) error: %v", tt.in, err)
			}
			if got.IsZero() {
				t.Fatalf("ParseVenueID(%q) returned zero id", tt.in)
			}
			if got.String() != tt.wantString {
				t.Errorf("String() = %q, want %q", got.String(), tt.wantString)
			}
		})
	}
}

func TestNewVenueID(t *testing.T) {
	a, b := db.NewVenueID(), db.NewVenueID()
	if a.IsZero() || b.IsZero() {
		t.Fatal("NewVenueID returned zero id")
	}
	if a == b {
		t.Fatal("NewVenueID returned duplicate ids")
	}
	parsed, err := db.ParseVenueID(a.String())
	if err != nil || parsed != a {
		t.Fatalf("round-trip: got %v, %v; want %v", parsed, err, a)
	}
}

func TestVenueIDValue(t *testing.T) {
	var zero db.VenueID
	if _, err := zero.Value(); !errors.Is(err, db.ErrNoVenue) {
		t.Errorf("zero.Value() error = %v, want ErrNoVenue", err)
	}

	id := db.NewVenueID()
	v, err := id.Value()
	if err != nil {
		t.Fatalf("Value() error: %v", err)
	}
	if v != id.String() {
		t.Errorf("Value() = %v, want %q", v, id.String())
	}
}

// The guard must run before a connection is acquired: a DB with no pool is
// enough, and fn must never be called.
func TestWithVenue_ZeroVenueRejectedBeforeSQL(t *testing.T) {
	var d db.DB
	called := false
	err := d.WithVenue(context.Background(), db.VenueID{}, func(pgx.Tx) error {
		called = true
		return nil
	})
	if !errors.Is(err, db.ErrNoVenue) {
		t.Fatalf("WithVenue(zero) error = %v, want ErrNoVenue", err)
	}
	if called {
		t.Fatal("WithVenue(zero) called fn")
	}
}
