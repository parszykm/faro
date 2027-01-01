package lamp

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/venue"
)

func TestRegisterAndService_Integration(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()

	migrator, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	defer migrator.Close(context.Background())

	ownerA, err := auth.CreateOwner(ctx, migrator, "lamp-a@faro.test", "strong-password-123")
	if err != nil {
		t.Fatalf("create owner A: %v", err)
	}
	ownerB, err := auth.CreateOwner(ctx, migrator, "lamp-b@faro.test", "strong-password-123")
	if err != nil {
		t.Fatalf("create owner B: %v", err)
	}

	venueSvc := venue.NewService(env.App)
	venueA, err := venueSvc.Create(ctx, ownerA, "Restauracja A")
	if err != nil {
		t.Fatalf("create venue A: %v", err)
	}
	venueB, err := venueSvc.Create(ctx, ownerB, "Restauracja B")
	if err != nil {
		t.Fatalf("create venue B: %v", err)
	}

	lampSvc := NewService(env.App)

	t.Run("empty_list_returns_non_nil_slice", func(t *testing.T) {
		list, err := lampSvc.List(ctx, venueA.ID)
		if err != nil {
			t.Fatalf("List empty: %v", err)
		}
		if list == nil || len(list) != 0 {
			t.Fatalf("List empty = %#v, want non-nil empty slice", list)
		}
	})

	t.Run("register_batch_and_verify_stored_secret_hash", func(t *testing.T) {
		registered, err := Register(ctx, migrator, 3)
		if err != nil {
			t.Fatalf("Register(3): %v", err)
		}
		if len(registered) != 3 {
			t.Fatalf("len(registered) = %d, want 3", len(registered))
		}

		for _, r := range registered {
			wantHash, ok := HashDeviceSecret(r.DeviceSecret)
			if !ok {
				t.Fatalf("HashDeviceSecret failed for registered lamp %s", r.ID)
			}
			var gotHash []byte
			var gotCode string
			if err := env.Admin.QueryRow(ctx, "SELECT pairing_code, device_secret_hash FROM public.lamps WHERE id = $1", r.ID).
				Scan(&gotCode, &gotHash); err != nil {
				t.Fatalf("admin query lamp %s: %v", r.ID, err)
			}
			if gotCode != r.PairingCode {
				t.Errorf("stored code = %q, want %q", gotCode, r.PairingCode)
			}
			if !bytes.Equal(gotHash, wantHash) {
				t.Errorf("stored secret hash mismatch for lamp %s", r.ID)
			}
		}

		// Pair lamp 0 with hyphenated lowercase code, extra spaces, decomposed Polish letter, and description.
		l0, err := lampSvc.Pair(ctx, venueA.ID, stringsLowerHyphen(registered[0].PairingCode), "  Ogro\u0301dek   1  ", "  Przy  tarasie  ")
		if err != nil {
			t.Fatalf("Pair lamp 0: %v", err)
		}
		if l0.ID != registered[0].ID || l0.VenueID != venueA.ID || l0.PairingCode != registered[0].PairingCode ||
			l0.Name != "Ogródek 1" || l0.Description != "Przy tarasie" || l0.PairedAt.IsZero() {
			t.Fatalf("unexpected paired lamp 0: %+v", l0)
		}

		// Pair lamp 1 without description.
		l1, err := lampSvc.Pair(ctx, venueA.ID, registered[1].PairingCode, "Bar", "   ")
		if err != nil {
			t.Fatalf("Pair lamp 1: %v", err)
		}
		if l1.Description != "" {
			t.Errorf("lamp 1 description = %q, want empty", l1.Description)
		}

		// Repeating own lamp returns *AlreadyPairedError with existing name.
		_, err = lampSvc.Pair(ctx, venueA.ID, registered[0].PairingCode, "Inna nazwa", "")
		var already *AlreadyPairedError
		if !errors.As(err, &already) {
			t.Fatalf("repeat pair err = %v, want *AlreadyPairedError", err)
		}
		if already.LampID != registered[0].ID || already.CurrentName != "Ogródek 1" {
			t.Errorf("AlreadyPairedError = %+v, want id=%s name=Ogródek 1", already, registered[0].ID)
		}

		// Duplicate name in same venue (case-insensitive) returns ErrNameTaken and leaves lamp 2 unpaired.
		if _, err := lampSvc.Pair(ctx, venueA.ID, registered[2].PairingCode, "OGRÓDEK 1", ""); !errors.Is(err, ErrNameTaken) {
			t.Fatalf("duplicate name err = %v, want ErrNameTaken", err)
		}

		// Unknown code returns ErrUnknownCode.
		if _, err := lampSvc.Pair(ctx, venueA.ID, "0000-0000", "Stolik 99", ""); !errors.Is(err, ErrUnknownCode) {
			t.Fatalf("unknown code err = %v, want ErrUnknownCode", err)
		}

		// Venue B trying Venue A's lamp gets ErrPairedElsewhere.
		if _, err := lampSvc.Pair(ctx, venueB.ID, registered[0].PairingCode, "Stolik B", ""); !errors.Is(err, ErrPairedElsewhere) {
			t.Fatalf("paired elsewhere err = %v, want ErrPairedElsewhere", err)
		}

		// Venue B can pair lamp 2 (still unpaired after A's name conflict) using the same name.
		l2, err := lampSvc.Pair(ctx, venueB.ID, registered[2].PairingCode, "ogródek 1", "")
		if err != nil {
			t.Fatalf("venue B pair lamp 2: %v", err)
		}
		if l2.VenueID != venueB.ID {
			t.Errorf("lamp 2 venue = %s, want %s", l2.VenueID, venueB.ID)
		}

		// List returns each venue's own lamps ordered by name, id.
		listA, err := lampSvc.List(ctx, venueA.ID)
		if err != nil {
			t.Fatalf("List venue A: %v", err)
		}
		if len(listA) != 2 || listA[0].Name != "Bar" || listA[1].Name != "Ogródek 1" {
			t.Errorf("List venue A = %+v, want [Bar, Ogródek 1]", listA)
		}

		listB, err := lampSvc.List(ctx, venueB.ID)
		if err != nil {
			t.Fatalf("List venue B: %v", err)
		}
		if len(listB) != 1 || listB[0].ID != registered[2].ID {
			t.Errorf("List venue B = %+v, want only lamp 2", listB)
		}
	})

	t.Run("list_reports_active_calls_of_own_venue", func(t *testing.T) {
		registered, err := Register(ctx, migrator, 2)
		if err != nil {
			t.Fatalf("Register: %v", err)
		}
		calling, err := lampSvc.Pair(ctx, venueA.ID, registered[0].PairingCode, "Calling", "")
		if err != nil {
			t.Fatalf("Pair: %v", err)
		}
		if _, err := lampSvc.Pair(ctx, venueB.ID, registered[1].PairingCode, "Calling", ""); err != nil {
			t.Fatalf("Pair: %v", err)
		}
		// An older dismissed call must neither show nor duplicate the lamp.
		calledAt := time.Now().UTC().Truncate(time.Microsecond)
		if _, err := env.Admin.Exec(ctx, `
			INSERT INTO public.active_calls (id, venue_id, lamp_id, called_at, dismissed_at) VALUES
			    ($1, $3, $4, $5::timestamptz - interval '1 hour', $5::timestamptz - interval '50 minutes'),
			    ($2, $3, $4, $5, NULL)`,
			uuid.New(), uuid.New(), venueA.ID, calling.ID, calledAt); err != nil {
			t.Fatalf("seed calls: %v", err)
		}

		listA, err := lampSvc.List(ctx, venueA.ID)
		if err != nil {
			t.Fatalf("List venue A: %v", err)
		}
		if len(listA) != 3 {
			t.Errorf("venue A lamps = %d, want 3", len(listA))
		}
		for _, l := range listA {
			switch {
			case l.ID == calling.ID && (l.ActiveCallAt == nil || !l.ActiveCallAt.Equal(calledAt)):
				t.Errorf("calling lamp ActiveCallAt = %v, want %s", l.ActiveCallAt, calledAt)
			case l.ID != calling.ID && l.ActiveCallAt != nil:
				t.Errorf("idle lamp %q ActiveCallAt = %s, want nil", l.Name, l.ActiveCallAt)
			}
		}
		listB, err := lampSvc.List(ctx, venueB.ID)
		if err != nil {
			t.Fatalf("List venue B: %v", err)
		}
		for _, l := range listB {
			if l.ActiveCallAt != nil {
				t.Errorf("venue B lamp %q shows a call of venue A", l.Name)
			}
		}
	})

	t.Run("register_retries_collision_and_rolls_back_failed_batch", func(t *testing.T) {
		var beforeCount int64
		if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.lamps").Scan(&beforeCount); err != nil {
			t.Fatalf("count before: %v", err)
		}

		// Seed one known code so the first attempt collides, then succeeds on retry.
		seedSeq := []string{"8888AAAA"}
		idx := 0
		if _, err := registerWithGenerators(ctx, migrator, 1, func() (string, error) {
			c := seedSeq[idx]
			idx++
			return c, nil
		}, GenerateDeviceSecret); err != nil {
			t.Fatalf("seed colliding code: %v", err)
		}

		// Retry succeeds: 2 collisions then a fresh code.
		retrySeq := []string{"8888AAAA", "8888AAAA", "8888AAAB"}
		rIdx := 0
		got, err := registerWithGenerators(ctx, migrator, 1, func() (string, error) {
			c := retrySeq[rIdx]
			rIdx++
			return c, nil
		}, GenerateDeviceSecret)
		if err != nil {
			t.Fatalf("retry register: %v", err)
		}
		if len(got) != 1 || got[0].PairingCode != "8888AAAB" {
			t.Fatalf("retry result = %+v, want 8888AAAB", got)
		}

		// Failed batch: lamp 1 inserts 8888AAAC, lamp 2 exhausts all 5 retries on 8888AAAA -> whole batch rolls back.
		failSeq := []string{"8888AAAC", "8888AAAA", "8888AAAA", "8888AAAA", "8888AAAA", "8888AAAA"}
		fIdx := 0
		_, err = registerWithGenerators(ctx, migrator, 2, func() (string, error) {
			c := failSeq[fIdx]
			fIdx++
			return c, nil
		}, GenerateDeviceSecret)
		if !errors.Is(err, ErrCodeCollision) {
			t.Fatalf("failed batch err = %v, want ErrCodeCollision", err)
		}

		var rolledBackCount int64
		if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.lamps WHERE pairing_code = '8888AAAC'").Scan(&rolledBackCount); err != nil {
			t.Fatalf("check rollback: %v", err)
		}
		if rolledBackCount != 0 {
			t.Errorf("lamp 1 from failed batch was not rolled back: count = %d, want 0", rolledBackCount)
		}

		var afterCount int64
		if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.lamps").Scan(&afterCount); err != nil {
			t.Fatalf("count after: %v", err)
		}
		if afterCount != beforeCount+2 {
			t.Errorf("total lamps = %d, want %d", afterCount, beforeCount+2)
		}
	})

	t.Run("register_invalid_count_and_zero_venue_rejected", func(t *testing.T) {
		for _, badCount := range []int{-1, 0, 101} {
			if _, err := Register(ctx, migrator, badCount); !errors.Is(err, ErrInvalidCount) {
				t.Errorf("Register(%d) err = %v, want ErrInvalidCount", badCount, err)
			}
		}
		if _, err := lampSvc.List(ctx, db.VenueID{}); !errors.Is(err, db.ErrNoVenue) {
			t.Errorf("List(zero venue) err = %v, want db.ErrNoVenue", err)
		}
		if _, err := lampSvc.Pair(ctx, db.VenueID{}, "7K3M-Q9TX", "Stolik 1", ""); !errors.Is(err, db.ErrNoVenue) {
			t.Errorf("Pair(zero venue) err = %v, want db.ErrNoVenue", err)
		}
	})
}

func stringsLowerHyphen(code string) string {
	b := []byte(FormatPairingCode(code))
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// Keep uuid imported and tested via AlreadyPairedError checks.
var _ = uuid.Nil
