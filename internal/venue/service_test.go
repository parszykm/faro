package venue_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/venue"
)

func TestNormalizeName(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"empty", "", "", true},
		{"whitespace_only", "   \t\n  ", "", true},
		{"single_char", "A", "A", false},
		{"trimmed", "  Bistro Faro  ", "Bistro Faro", false},
		{"multibyte_utf8", "  Café Żółć  ", "Café Żółć", false},
		{"exact_120_runes", strings.Repeat("ż", 120), strings.Repeat("ż", 120), false},
		{"nul_character", "Bistro\x00Faro", "", true},
		{"control_character", "Bistro\nFaro", "", true},
		{"over_121_runes", strings.Repeat("ż", 121), "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := venue.NormalizeName(tc.raw)
			if tc.wantErr {
				if !errors.Is(err, venue.ErrInvalidName) {
					t.Fatalf("NormalizeName(%q) = (%q, %v), want ErrInvalidName", tc.raw, got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeName(%q) unexpected err = %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeName(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func seedTestOwner(ctx context.Context, t *testing.T, migratorDSN, email string) uuid.UUID {
	t.Helper()
	conn, err := pgx.Connect(ctx, migratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	defer conn.Close(context.Background())

	id, err := auth.CreateOwner(ctx, conn, email, "owner-venue-test-password")
	if err != nil {
		t.Fatalf("CreateOwner(%s): %v", email, err)
	}
	return id
}

func TestService_CreateGetIsolationAndConcurrency(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()
	svc := venue.NewService(env.App)

	ownerA := seedTestOwner(ctx, t, env.MigratorDSN, "venue-a@faro.test")
	ownerB := seedTestOwner(ctx, t, env.MigratorDSN, "venue-b@faro.test")
	ownerC := seedTestOwner(ctx, t, env.MigratorDSN, "venue-c@faro.test")

	// Owner A creates Venue A (trimmed).
	vA, err := svc.Create(ctx, ownerA, "  Bistro Roma  ")
	if err != nil {
		t.Fatalf("Create(ownerA): %v", err)
	}
	if vA.ID.IsZero() || vA.Name != "Bistro Roma" || vA.CreatedAt.IsZero() {
		t.Fatalf("unexpected vA: %+v", vA)
	}

	// Owner B can create a venue with the exact same name (no cross-tenant leakage).
	vB, err := svc.Create(ctx, ownerB, "Bistro Roma")
	if err != nil {
		t.Fatalf("Create(ownerB same name): %v", err)
	}
	if vB.ID == vA.ID {
		t.Fatal("ownerB got ownerA's venue ID")
	}

	// Get returns own venue and rejects unknown venue IDs.
	gotA, err := svc.Get(ctx, vA.ID)
	if err != nil || gotA.ID != vA.ID || gotA.Name != "Bistro Roma" {
		t.Fatalf("Get(vA) = (%+v, %v), want %+v", gotA, err, vA)
	}
	if _, err := svc.Get(ctx, db.NewVenueID()); !errors.Is(err, venue.ErrNotFound) {
		t.Fatalf("Get(unknown) error = %v, want ErrNotFound", err)
	}

	// RLS check: inside Venue A's context, Venue B's row is invisible.
	err = env.App.WithVenue(ctx, vA.ID, func(tx pgx.Tx) error {
		var name string
		scanErr := tx.QueryRow(ctx, "SELECT name FROM public.venues WHERE id = $1", vB.ID).Scan(&name)
		if !errors.Is(scanErr, pgx.ErrNoRows) {
			t.Errorf("Venue A saw Venue B (%q, err=%v), want pgx.ErrNoRows", name, scanErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithVenue isolation probe: %v", err)
	}

	// Concurrent Create for Owner C: exactly 1 succeeds and N-1 return ErrAlreadyExists.
	const workers = 5
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		conflicts int
		otherErrs []error
	)
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, createErr := svc.Create(ctx, ownerC, "Concurrent Cafe")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case createErr == nil:
				succeeded++
			case errors.Is(createErr, venue.ErrAlreadyExists):
				conflicts++
			default:
				otherErrs = append(otherErrs, createErr)
			}
		}()
	}
	close(start)
	wg.Wait()

	if succeeded != 1 || conflicts != workers-1 || len(otherErrs) > 0 {
		t.Fatalf("concurrent Create: succeeded=%d conflicts=%d other=%v, want 1/%d/[]",
			succeeded, conflicts, otherErrs, workers-1)
	}
}
