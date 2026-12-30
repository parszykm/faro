package db_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
)

type pairLampOutcome struct {
	outcome     string
	lampID      *uuid.UUID
	currentName *string
}

func TestLampsIsolation(t *testing.T) {
	env := dbtest.New(t, dbtest.WithMaxConns(4))
	ctx := context.Background()

	venueA, venueB := db.NewVenueID(), db.NewVenueID()
	ownerA := seedOwner(ctx, t, env, "lamps-owner-a@faro.test")
	ownerB := seedOwner(ctx, t, env, "lamps-owner-b@faro.test")
	seedBareVenue(ctx, t, env.App, venueA, ownerA, "Venue A")
	seedBareVenue(ctx, t, env.App, venueB, ownerB, "Venue B")

	t.Run("register_lamp_collision_returns_false_and_preserves_existing", func(t *testing.T) {
		firstID := uuid.New()
		if ok := registerLamp(ctx, t, env, firstID, "7K3MQ9TA", "secret-a"); !ok {
			t.Fatalf("first register_lamp = false, want true")
		}
		if ok := registerLamp(ctx, t, env, uuid.New(), "7K3MQ9TA", "secret-a-dup"); ok {
			t.Fatalf("duplicate register_lamp = true, want false")
		}

		var gotID uuid.UUID
		if err := env.Admin.QueryRow(ctx, "SELECT id FROM public.lamps WHERE pairing_code = $1", "7K3MQ9TA").Scan(&gotID); err != nil {
			t.Fatalf("admin query lamp: %v", err)
		}
		if gotID != firstID {
			t.Errorf("existing lamp id = %s, want %s", gotID, firstID)
		}
	})

	t.Run("select_visibility_and_without_venue_fail_closed", func(t *testing.T) {
		lampA := uuid.New()
		lampB := uuid.New()
		lampUnpaired := uuid.New()
		requireRegisterLamp(ctx, t, env, lampA, "7K3MQ9TB", "secret-b")
		requireRegisterLamp(ctx, t, env, lampB, "7K3MQ9TC", "secret-c")
		requireRegisterLamp(ctx, t, env, lampUnpaired, "7K3MQ9TD", "secret-d")

		desc := "Near the window"
		gotA := pairLamp(ctx, t, env.App, venueA, "7K3MQ9TB", "Stolik 1", &desc)
		if gotA.outcome != "paired" || gotA.lampID == nil || *gotA.lampID != lampA {
			t.Fatalf("pair lamp A = %+v, want paired with id %s", gotA, lampA)
		}
		gotB := pairLamp(ctx, t, env.App, venueB, "7K3MQ9TC", "Stolik 1", nil)
		if gotB.outcome != "paired" || gotB.lampID == nil || *gotB.lampID != lampB {
			t.Fatalf("pair lamp B = %+v, want paired with id %s", gotB, lampB)
		}

		// Venue A sees only its own lamp, never Venue B's or unpaired lamps.
		withVenue(ctx, t, env.App, venueA, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, "SELECT id, pairing_code, venue_id, name, description, paired_at FROM public.lamps")
			if err != nil {
				t.Fatalf("select lamps under venue A: %v", err)
			}
			defer rows.Close()

			var ids []uuid.UUID
			for rows.Next() {
				var (
					id       uuid.UUID
					code     string
					vID      uuid.UUID
					name     string
					gotDesc  *string
					pairedAt time.Time
				)
				if err := rows.Scan(&id, &code, &vID, &name, &gotDesc, &pairedAt); err != nil {
					t.Fatalf("scan lamp: %v", err)
				}
				ids = append(ids, id)
				if code != "7K3MQ9TB" || vID.String() != venueA.String() || name != "Stolik 1" || gotDesc == nil || *gotDesc != desc || pairedAt.IsZero() {
					t.Errorf("unexpected lamp row: id=%s code=%q venue=%s name=%q desc=%v pairedAt=%v", id, code, vID, name, deref(gotDesc), pairedAt)
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("rows.Err: %v", err)
			}
			if len(ids) != 1 || ids[0] != lampA {
				t.Errorf("lamps visible to venue A = %v, want [%s]", ids, lampA)
			}

			for _, hidden := range []uuid.UUID{lampB, lampUnpaired} {
				var id uuid.UUID
				if err := tx.QueryRow(ctx, "SELECT id FROM public.lamps WHERE id = $1", hidden).Scan(&id); !errors.Is(err, pgx.ErrNoRows) {
					t.Errorf("venue A selecting hidden lamp %s: err = %v, want pgx.ErrNoRows", hidden, err)
				}
			}
			return nil
		})

		// Without a venue context, nothing is visible and pair_lamp raises 42501.
		withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
			if n := count(ctx, t, tx, "lamps"); n != 0 {
				t.Errorf("lamps visible without venue = %d, want 0", n)
			}
			return nil
		})
		err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			var out pairLampOutcome
			return tx.QueryRow(ctx, "SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)", "7K3MQ9TD", "Orphan", nil).
				Scan(&out.outcome, &out.lampID, &out.currentName)
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)

		// Malformed venue context fails closed with 22P02.
		err = env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.current_venue_id', 'not-a-uuid', true)"); err != nil {
				return err
			}
			var n int64
			return tx.QueryRow(ctx, "SELECT count(*) FROM public.lamps").Scan(&n)
		})
		requireSQLState(t, err, sqlstateInvalidTextRep)
	})

	t.Run("app_user_denied_secret_hash_direct_writes_and_register_lamp", func(t *testing.T) {
		secretHash := sha256.Sum256([]byte("direct-insert-secret"))
		statements := []struct {
			name string
			sql  string
			args []any
		}{
			{"select_secret_hash", "SELECT device_secret_hash FROM public.lamps", nil},
			{"select_star", "SELECT * FROM public.lamps", nil},
			{"direct_insert", "INSERT INTO public.lamps (id, pairing_code, device_secret_hash) VALUES ($1, $2, $3)", []any{uuid.New(), "7K3MQ9TE", secretHash[:]}},
			{"direct_update", "UPDATE public.lamps SET name = 'Hijacked'", nil},
			{"direct_delete", "DELETE FROM public.lamps", nil},
			{"call_register_lamp", "SELECT app_sys.register_lamp($1, $2, $3)", []any{uuid.New(), "7K3MQ9TF", secretHash[:]}},
		}
		for _, tc := range statements {
			t.Run("with_venue_"+tc.name, func(t *testing.T) {
				err := env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, tc.sql, tc.args...)
					return err
				})
				requireSQLState(t, err, sqlstateInsufficientPrivilege)
			})
			t.Run("without_venue_"+tc.name, func(t *testing.T) {
				err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, tc.sql, tc.args...)
					return err
				})
				requireSQLState(t, err, sqlstateInsufficientPrivilege)
			})
		}
	})

	t.Run("pair_lamp_all_four_outcomes", func(t *testing.T) {
		lampID := uuid.New()
		requireRegisterLamp(ctx, t, env, lampID, "7K3MQ9TG", "secret-g")

		// 1. unknown_code
		unknown := pairLamp(ctx, t, env.App, venueA, "00000000", "Stolik 99", nil)
		if unknown.outcome != "unknown_code" || unknown.lampID != nil || unknown.currentName != nil {
			t.Fatalf("unknown code = %+v, want outcome=unknown_code with nil identifiers", unknown)
		}

		// 2. paired
		paired := pairLamp(ctx, t, env.App, venueA, "7K3MQ9TG", "Stolik 5", nil)
		if paired.outcome != "paired" || paired.lampID == nil || *paired.lampID != lampID || paired.currentName == nil || *paired.currentName != "Stolik 5" {
			t.Fatalf("paired = %+v, want outcome=paired id=%s name=Stolik 5", paired, lampID)
		}

		// 3. already_paired (same venue, different requested name)
		already := pairLamp(ctx, t, env.App, venueA, "7K3MQ9TG", "Stolik 7", nil)
		if already.outcome != "already_paired" || already.lampID == nil || *already.lampID != lampID || already.currentName == nil || *already.currentName != "Stolik 5" {
			t.Fatalf("already_paired = %+v, want outcome=already_paired id=%s current_name=Stolik 5", already, lampID)
		}

		// 4. paired_elsewhere (other venue gets zero identifiers and leaves A's row intact)
		elsewhere := pairLamp(ctx, t, env.App, venueB, "7K3MQ9TG", "Stolik B", nil)
		if elsewhere.outcome != "paired_elsewhere" || elsewhere.lampID != nil || elsewhere.currentName != nil {
			t.Fatalf("paired_elsewhere = %+v, want outcome=paired_elsewhere with nil identifiers", elsewhere)
		}

		var gotVenue uuid.UUID
		var gotName string
		if err := env.Admin.QueryRow(ctx, "SELECT venue_id, name FROM public.lamps WHERE id = $1", lampID).Scan(&gotVenue, &gotName); err != nil {
			t.Fatalf("admin verify lamp after paired_elsewhere: %v", err)
		}
		if gotVenue.String() != venueA.String() || gotName != "Stolik 5" {
			t.Errorf("lamp modified after rejected pair attempts: venue=%s name=%q, want venue=%s name=Stolik 5", gotVenue, gotName, venueA)
		}
	})

	t.Run("concurrent_pairing_single_winner", func(t *testing.T) {
		// Deterministic lock-contention check: Venue A acquires FOR UPDATE and
		// holds the transaction open while Venue B blocks on the same lamp.
		lockedLamp := uuid.New()
		requireRegisterLamp(ctx, t, env, lockedLamp, "7K3MQ9TH", "secret-h")

		locked := make(chan struct{})
		release := make(chan struct{})
		errCh := make(chan error, 1)
		var outA pairLampOutcome
		go func() {
			errCh <- env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
				if err := tx.QueryRow(ctx, "SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)", "7K3MQ9TH", "Lock A", nil).
					Scan(&outA.outcome, &outA.lampID, &outA.currentName); err != nil {
					return err
				}
				close(locked)
				<-release
				return nil
			})
		}()

		<-locked
		bDone := make(chan pairLampOutcome, 1)
		bErrCh := make(chan error, 1)
		go func() {
			var outB pairLampOutcome
			err := env.App.WithVenue(ctx, venueB, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, "SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)", "7K3MQ9TH", "Lock B", nil).
					Scan(&outB.outcome, &outB.lampID, &outB.currentName)
			})
			bErrCh <- err
			bDone <- outB
		}()

		// Give Venue B a moment to block on FOR UPDATE before releasing A.
		time.Sleep(50 * time.Millisecond)
		close(release)

		if err := <-errCh; err != nil {
			t.Fatalf("venue A pair_lamp: %v", err)
		}
		if err := <-bErrCh; err != nil {
			t.Fatalf("venue B pair_lamp: %v", err)
		}
		outB := <-bDone
		if outA.outcome != "paired" {
			t.Errorf("venue A outcome = %q, want paired", outA.outcome)
		}
		if outB.outcome != "paired_elsewhere" || outB.lampID != nil || outB.currentName != nil {
			t.Errorf("venue B outcome = %+v, want paired_elsewhere with nil identifiers", outB)
		}

		// Simultaneous barrier race across two venues.
		raceLamp := uuid.New()
		requireRegisterLamp(ctx, t, env, raceLamp, "7K3MQ9TJ", "secret-j")

		start := make(chan struct{})
		var wg sync.WaitGroup
		outcomes := make([]pairLampOutcome, 2)
		errs := make([]error, 2)
		venues := []db.VenueID{venueA, venueB}
		names := []string{"Race A", "Race B"}

		for i := range 2 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				errs[idx] = env.App.WithVenue(ctx, venues[idx], func(tx pgx.Tx) error {
					return tx.QueryRow(ctx, "SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)", "7K3MQ9TJ", names[idx], nil).
						Scan(&outcomes[idx].outcome, &outcomes[idx].lampID, &outcomes[idx].currentName)
				})
			}(i)
		}
		close(start)
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("race goroutine %d failed: %v", i, err)
			}
		}
		pairedCount, elsewhereCount := 0, 0
		for _, o := range outcomes {
			switch o.outcome {
			case "paired":
				pairedCount++
			case "paired_elsewhere":
				elsewhereCount++
				if o.lampID != nil || o.currentName != nil {
					t.Errorf("race loser leaked identifiers: %+v", o)
				}
			default:
				t.Errorf("unexpected race outcome: %+v", o)
			}
		}
		if pairedCount != 1 || elsewhereCount != 1 {
			t.Errorf("race outcomes = %+v, want 1 paired and 1 paired_elsewhere", outcomes)
		}
	})

	t.Run("case_insensitive_polish_name_uniqueness", func(t *testing.T) {
		lamp1 := uuid.New()
		lamp2 := uuid.New()
		requireRegisterLamp(ctx, t, env, lamp1, "7K3MQ9TK", "secret-k")
		requireRegisterLamp(ctx, t, env, lamp2, "7K3MQ9TM", "secret-m")

		first := pairLamp(ctx, t, env.App, venueA, "7K3MQ9TK", "OGRÓDEK 1", nil)
		if first.outcome != "paired" {
			t.Fatalf("pair lamp1 = %+v, want paired", first)
		}

		// Same venue, different Polish letter case -> unique violation on lamps_venue_id_name_key.
		err := env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
			var out pairLampOutcome
			return tx.QueryRow(ctx, "SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)", "7K3MQ9TM", "ogródek 1", nil).
				Scan(&out.outcome, &out.lampID, &out.currentName)
		})
		requireSQLState(t, err, sqlstateUniqueViolation)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "lamps_venue_id_name_key" {
			t.Errorf("constraint = %q, want lamps_venue_id_name_key", pgErr.ConstraintName)
		}

		// Conflict rolled back, so lamp2 remains unpaired.
		var lamp2Venue *uuid.UUID
		if err := env.Admin.QueryRow(ctx, "SELECT venue_id FROM public.lamps WHERE id = $1", lamp2).Scan(&lamp2Venue); err != nil {
			t.Fatalf("admin check lamp2: %v", err)
		}
		if lamp2Venue != nil {
			t.Errorf("lamp2 venue_id after conflict = %s, want NULL", *lamp2Venue)
		}

		// Different venue can use the exact same name.
		otherVenue := pairLamp(ctx, t, env.App, venueB, "7K3MQ9TM", "ogródek 1", nil)
		if otherVenue.outcome != "paired" || otherVenue.lampID == nil || *otherVenue.lampID != lamp2 {
			t.Fatalf("venue B pairing same name = %+v, want paired with id %s", otherVenue, lamp2)
		}
	})
}

func seedBareVenue(ctx context.Context, t *testing.T, d *db.DB, venue db.VenueID, ownerID uuid.UUID, name string) {
	t.Helper()
	withVenue(ctx, t, d, venue, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, $3)", venue, ownerID, name)
		return err
	})
}

func registerLamp(ctx context.Context, t *testing.T, env *dbtest.Env, id uuid.UUID, code, secretSeed string) bool {
	t.Helper()
	conn, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect as app_migrator to register lamp %s: %v", code, err)
	}
	defer conn.Close(context.Background())

	sum := sha256.Sum256([]byte(secretSeed))
	var inserted bool
	if err := conn.QueryRow(ctx, "SELECT app_sys.register_lamp($1, $2, $3)", id, code, sum[:]).Scan(&inserted); err != nil {
		t.Fatalf("register_lamp(%s): %v", code, err)
	}
	return inserted
}

func requireRegisterLamp(ctx context.Context, t *testing.T, env *dbtest.Env, id uuid.UUID, code, secretSeed string) {
	t.Helper()
	if !registerLamp(ctx, t, env, id, code, secretSeed) {
		t.Fatalf("register_lamp(%s) returned false, want true", code)
	}
}

func pairLamp(ctx context.Context, t *testing.T, d *db.DB, venue db.VenueID, code, name string, desc *string) pairLampOutcome {
	t.Helper()
	var out pairLampOutcome
	withVenue(ctx, t, d, venue, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)", code, name, desc).
			Scan(&out.outcome, &out.lampID, &out.currentName)
	})
	return out
}
