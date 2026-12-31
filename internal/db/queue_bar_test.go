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

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
)

const insertCallSQL = "INSERT INTO public.active_calls (id, venue_id, lamp_id, called_at) VALUES ($1, $2, $3, $4)"

func TestActiveCallsIsolation(t *testing.T) {
	env := dbtest.New(t, dbtest.WithMaxConns(10))
	ctx := context.Background()

	venueA, venueB := db.NewVenueID(), db.NewVenueID()
	seedBareVenue(ctx, t, env.App, venueA, seedOwner(ctx, t, env, "calls-a@faro.test"), "Venue A")
	seedBareVenue(ctx, t, env.App, venueB, seedOwner(ctx, t, env, "calls-b@faro.test"), "Venue B")

	// lampBIdle never calls, so inserts for it reach the foreign key check
	// instead of the one-active-call-per-lamp index.
	lampA, lampB, lampBIdle, lampUnpaired := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	requireRegisterLamp(ctx, t, env, lampA, "CA11AAAA", "calls-secret-a")
	requireRegisterLamp(ctx, t, env, lampB, "CA11BBBB", "calls-secret-b")
	requireRegisterLamp(ctx, t, env, lampUnpaired, "CA11CCCC", "calls-secret-c")
	requireRegisterLamp(ctx, t, env, lampBIdle, "CA11DDDD", "calls-secret-d")
	pairLamp(ctx, t, env.App, venueA, "CA11AAAA", "Table A", nil)
	pairLamp(ctx, t, env.App, venueB, "CA11BBBB", "Table B", nil)
	pairLamp(ctx, t, env.App, venueB, "CA11DDDD", "Table B idle", nil)

	calledAt := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond)
	callB := uuid.New()
	withVenue(ctx, t, env.App, venueB, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, insertCallSQL, callB, venueB, lampB, calledAt)
		return err
	})

	t.Run("select_is_venue_scoped", func(t *testing.T) {
		withVenue(ctx, t, env.App, venueA, func(tx pgx.Tx) error {
			if n := count(ctx, t, tx, "active_calls"); n != 0 {
				t.Errorf("calls visible to venue A = %d, want 0", n)
			}
			return nil
		})
		withVenue(ctx, t, env.App, venueB, func(tx pgx.Tx) error {
			if n := count(ctx, t, tx, "active_calls"); n != 1 {
				t.Errorf("calls visible to venue B = %d, want 1", n)
			}
			return nil
		})
		withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
			if n := count(ctx, t, tx, "active_calls"); n != 0 {
				t.Errorf("calls visible without venue = %d, want 0", n)
			}
			return nil
		})
	})

	t.Run("invalid_inserts_rejected", func(t *testing.T) {
		cases := []struct {
			name      string
			rowVenue  db.VenueID
			lamp      uuid.UUID
			wantState string
		}{
			{"row_for_other_venue", venueB, lampB, sqlstateInsufficientPrivilege},
			{"other_venues_lamp", venueA, lampBIdle, sqlstateForeignKeyViolation},
			{"unpaired_lamp", venueA, lampUnpaired, sqlstateForeignKeyViolation},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, insertCallSQL, uuid.New(), tc.rowVenue, tc.lamp, calledAt)
					return err
				})
				requireSQLState(t, err, tc.wantState)
			})
		}
		err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, insertCallSQL, uuid.New(), venueA, lampA, calledAt)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
	})

	t.Run("update_and_delete_denied", func(t *testing.T) {
		for _, sql := range []string{
			"UPDATE public.active_calls SET called_at = now()",
			"DELETE FROM public.active_calls",
		} {
			err := env.App.WithVenue(ctx, venueB, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, sql)
				return err
			})
			requireSQLState(t, err, sqlstateInsufficientPrivilege)
		}
	})

	t.Run("concurrent_inserts_keep_one_active_call", func(t *testing.T) {
		const workers = 8
		start := make(chan struct{})
		var wg sync.WaitGroup
		inserted := make([]bool, workers)
		times := make([]time.Time, workers)
		errs := make([]error, workers)
		for i := range workers {
			times[i] = calledAt.Add(-time.Duration(i) * time.Second)
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[i] = env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
					tag, err := tx.Exec(ctx, insertCallSQL+" ON CONFLICT (lamp_id) WHERE dismissed_at IS NULL DO NOTHING",
						uuid.New(), venueA, lampA, times[i])
					inserted[i] = tag.RowsAffected() == 1
					return err
				})
			}()
		}
		close(start)
		wg.Wait()

		winner := -1
		for i := range workers {
			if errs[i] != nil {
				t.Fatalf("worker %d: %v", i, errs[i])
			}
			if inserted[i] {
				if winner >= 0 {
					t.Fatalf("workers %d and %d both inserted a call", winner, i)
				}
				winner = i
			}
		}
		if winner < 0 {
			t.Fatal("no worker inserted a call")
		}

		var got time.Time
		withVenue(ctx, t, env.App, venueA, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT called_at FROM public.active_calls WHERE lamp_id = $1", lampA).Scan(&got)
		})
		if !got.Equal(times[winner]) {
			t.Errorf("called_at = %s, want the first insert's %s", got, times[winner])
		}
	})

	t.Run("dismissed_call_allows_a_new_active_one", func(t *testing.T) {
		if _, err := env.Admin.Exec(ctx, "UPDATE public.active_calls SET dismissed_at = now() WHERE lamp_id = $1", lampB); err != nil {
			t.Fatalf("dismiss as admin: %v", err)
		}
		withVenue(ctx, t, env.App, venueB, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, insertCallSQL, uuid.New(), venueB, lampB, time.Now())
			return err
		})
	})

	t.Run("authenticate_device", func(t *testing.T) {
		cases := []struct {
			name, secret string
			wantLamp     uuid.UUID
			wantVenue    string
		}{
			{"paired_a", "calls-secret-a", lampA, venueA.String()},
			{"paired_b", "calls-secret-b", lampB, venueB.String()},
			{"unpaired", "calls-secret-c", lampUnpaired, "<NULL>"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				lamp, venue, err := authenticateDevice(ctx, env.App, tc.secret)
				if err != nil {
					t.Fatalf("authenticate_device: %v", err)
				}
				if lamp != tc.wantLamp || deref(venue) != tc.wantVenue {
					t.Errorf("got lamp=%s venue=%s, want lamp=%s venue=%s", lamp, deref(venue), tc.wantLamp, tc.wantVenue)
				}
			})
		}
		if _, _, err := authenticateDevice(ctx, env.App, "no-such-secret"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("unknown secret: err = %v, want pgx.ErrNoRows", err)
		}

		err := env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT device_secret_hash FROM public.lamps")
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
	})
}

func TestBarAccessIsolation(t *testing.T) {
	env := dbtest.New(t, dbtest.WithMaxConns(10))
	ctx := context.Background()

	venueA, venueB := db.NewVenueID(), db.NewVenueID()
	seedBareVenue(ctx, t, env.App, venueA, seedOwner(ctx, t, env, "bar-a@faro.test"), "Venue A")
	seedBareVenue(ctx, t, env.App, venueB, seedOwner(ctx, t, env, "bar-b@faro.test"), "Venue B")

	t.Run("secrets_and_direct_writes_denied", func(t *testing.T) {
		statements := []struct{ name, sql string }{
			{"select_codes", "SELECT id FROM public.bar_pairing_codes"},
			{"insert_codes", "INSERT INTO public.bar_pairing_codes (id) VALUES (gen_random_uuid())"},
			{"update_codes", "UPDATE public.bar_pairing_codes SET expires_at = now()"},
			{"delete_codes", "DELETE FROM public.bar_pairing_codes"},
			{"select_token_hash", "SELECT token_hash FROM public.bar_sessions"},
			{"select_star_sessions", "SELECT * FROM public.bar_sessions"},
			{"insert_sessions", "INSERT INTO public.bar_sessions (id) VALUES (gen_random_uuid())"},
			{"update_sessions", "UPDATE public.bar_sessions SET expires_at = now()"},
		}
		for _, tc := range statements {
			t.Run(tc.name, func(t *testing.T) {
				err := env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, tc.sql)
					return err
				})
				requireSQLState(t, err, sqlstateInsufficientPrivilege)
			})
		}
	})

	t.Run("create_code_requires_venue", func(t *testing.T) {
		err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			return createBarCode(ctx, tx, "no-venue", nil, time.Now().Add(time.Minute))
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
	})

	t.Run("new_code_replaces_unused_one_of_same_venue_only", func(t *testing.T) {
		label := "Main Bar"
		requireBarCode(ctx, t, env.App, venueB, "b-kept", nil, time.Minute)
		requireBarCode(ctx, t, env.App, venueA, "a-old", nil, time.Minute)
		requireBarCode(ctx, t, env.App, venueA, "a-new", &label, time.Minute)

		if _, err := exchangeBarCode(ctx, env.App, "a-old", uuid.New(), "tok-old"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("replaced code: err = %v, want pgx.ErrNoRows", err)
		}
		got, err := exchangeBarCode(ctx, env.App, "a-new", uuid.New(), "tok-a-new")
		if err != nil {
			t.Fatalf("exchange new code: %v", err)
		}
		if got.venueID.String() != venueA.String() || got.venueName != "Venue A" || deref(got.label) != label {
			t.Errorf("exchange = %+v (label %s), want venue A with label %q", got, deref(got.label), label)
		}
		got, err = exchangeBarCode(ctx, env.App, "b-kept", uuid.New(), "tok-b-kept")
		if err != nil {
			t.Fatalf("exchange venue B code: %v", err)
		}
		if got.venueID.String() != venueB.String() || got.label != nil {
			t.Errorf("exchange = %+v, want venue B without label", got)
		}
	})

	t.Run("simultaneous_code_creation_succeeds", func(t *testing.T) {
		start := make(chan struct{})
		errs := make(chan error, 4)
		for i := range cap(errs) {
			go func() {
				<-start
				errs <- env.App.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
					return createBarCode(ctx, tx, "simultaneous-"+string(rune('a'+i)), nil, time.Now().Add(time.Minute))
				})
			}()
		}
		close(start)
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Errorf("create_bar_pairing_code: %v", err)
			}
		}
	})

	t.Run("concurrent_exchange_creates_one_session", func(t *testing.T) {
		requireBarCode(ctx, t, env.App, venueA, "race", nil, time.Minute)
		const workers = 8
		start := make(chan struct{})
		errs := make(chan error, workers)
		for range workers {
			go func() {
				<-start
				_, err := exchangeBarCode(ctx, env.App, "race", uuid.New(), "race-"+uuid.NewString())
				errs <- err
			}()
		}
		close(start)
		wins := 0
		for range workers {
			switch err := <-errs; {
			case err == nil:
				wins++
			case !errors.Is(err, pgx.ErrNoRows):
				t.Errorf("exchange: %v", err)
			}
		}
		if wins != 1 {
			t.Errorf("successful exchanges = %d, want 1", wins)
		}
	})

	t.Run("expired_code_rejected", func(t *testing.T) {
		requireBarCode(ctx, t, env.App, venueA, "expired", nil, -time.Second)
		if _, err := exchangeBarCode(ctx, env.App, "expired", uuid.New(), "tok-expired"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expired code: err = %v, want pgx.ErrNoRows", err)
		}
	})

	t.Run("sessions_listed_and_deleted_per_venue", func(t *testing.T) {
		requireBarCode(ctx, t, env.App, venueB, "b-list", nil, time.Minute)
		sessionB := uuid.New()
		if _, err := exchangeBarCode(ctx, env.App, "b-list", sessionB, "tok-b-list"); err != nil {
			t.Fatalf("exchange: %v", err)
		}
		withVenue(ctx, t, env.App, venueA, func(tx pgx.Tx) error {
			for _, v := range queryStrings(ctx, t, tx, "SELECT venue_id::text FROM public.bar_sessions") {
				if v != venueA.String() {
					t.Errorf("venue A sees a session of venue %s", v)
				}
			}
			requireRowsAffected(ctx, t, tx, 0, "DELETE FROM public.bar_sessions WHERE id = $1", sessionB)
			return nil
		})
		withVenue(ctx, t, env.App, venueB, func(tx pgx.Tx) error {
			requireRowsAffected(ctx, t, tx, 1, "DELETE FROM public.bar_sessions WHERE id = $1", sessionB)
			return nil
		})
		if _, err := authenticateBar(ctx, env.App, "tok-b-list"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("revoked session: err = %v, want pgx.ErrNoRows", err)
		}
	})

	t.Run("authenticate_expiry_and_sliding_refresh", func(t *testing.T) {
		requireBarCode(ctx, t, env.App, venueA, "slide", nil, time.Minute)
		id := uuid.New()
		if _, err := exchangeBarCode(ctx, env.App, "slide", id, "tok-slide"); err != nil {
			t.Fatalf("exchange: %v", err)
		}
		set := func(assignments string) {
			t.Helper()
			if _, err := env.Admin.Exec(ctx, "UPDATE public.bar_sessions SET "+assignments+" WHERE id = $1", id); err != nil {
				t.Fatalf("set %s: %v", assignments, err)
			}
		}
		auth := func() barAuth {
			t.Helper()
			got, err := authenticateBar(ctx, env.App, "tok-slide")
			if err != nil {
				t.Fatalf("authenticate_bar_session: %v", err)
			}
			return got
		}

		if got := auth(); got.refreshed || got.sessionID != id || got.venueID.String() != venueA.String() || got.venueName != "Venue A" {
			t.Errorf("fresh session = %+v, want unrefreshed session %s in venue A", got, id)
		}

		set("last_seen_at = now() - interval '61 minutes', expires_at = now() + interval '1 day', absolute_expires_at = now() + interval '80 days'")
		got := auth()
		if left := time.Until(got.expiresAt); !got.refreshed || left < 29*24*time.Hour || left > 31*24*time.Hour {
			t.Errorf("after an hour: refreshed=%v expires in %s, want refreshed to about 30 days", got.refreshed, left)
		}
		if got := auth(); got.refreshed {
			t.Error("second authenticate within the hour refreshed again")
		}

		set("last_seen_at = now() - interval '61 minutes', expires_at = now() + interval '1 day', absolute_expires_at = now() + interval '2 days'")
		if left := time.Until(auth().expiresAt); left > 49*time.Hour {
			t.Errorf("refresh passed the absolute limit: expires in %s, want at most 2 days", left)
		}

		set("expires_at = now() - interval '1 second'")
		if _, err := authenticateBar(ctx, env.App, "tok-slide"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expired session: err = %v, want pgx.ErrNoRows", err)
		}

		// The next pairing for this venue prunes the expired session.
		requireBarCode(ctx, t, env.App, venueA, "prune", nil, time.Minute)
		if _, err := exchangeBarCode(ctx, env.App, "prune", uuid.New(), "tok-prune"); err != nil {
			t.Fatalf("exchange: %v", err)
		}
		var left int
		if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.bar_sessions WHERE id = $1", id).Scan(&left); err != nil {
			t.Fatalf("count expired session: %v", err)
		}
		if left != 0 {
			t.Error("expired session was not pruned")
		}
	})
}

func hashOf(seed string) []byte {
	sum := sha256.Sum256([]byte(seed))
	return sum[:]
}

func authenticateDevice(ctx context.Context, d *db.DB, secret string) (lamp uuid.UUID, venue *string, err error) {
	err = d.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT lamp_id, venue_id::text FROM app_sys.authenticate_device($1)", hashOf(secret)).Scan(&lamp, &venue)
	})
	return lamp, venue, err
}

func createBarCode(ctx context.Context, tx pgx.Tx, code string, label *string, expiresAt time.Time) error {
	_, err := tx.Exec(ctx, "SELECT app_sys.create_bar_pairing_code($1, $2, $3, $4)", uuid.New(), hashOf(code), label, expiresAt)
	return err
}

func requireBarCode(ctx context.Context, t *testing.T, d *db.DB, venue db.VenueID, code string, label *string, ttl time.Duration) {
	t.Helper()
	withVenue(ctx, t, d, venue, func(tx pgx.Tx) error {
		return createBarCode(ctx, tx, code, label, time.Now().Add(ttl))
	})
}

type barExchange struct {
	venueID   uuid.UUID
	venueName string
	label     *string
}

func exchangeBarCode(ctx context.Context, d *db.DB, code string, sessionID uuid.UUID, token string) (barExchange, error) {
	var out barExchange
	now := time.Now()
	err := d.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT venue_id, venue_name, label FROM app_sys.exchange_bar_pairing_code($1, $2, $3, $4, $5)",
			hashOf(code), sessionID, hashOf(token), now.Add(30*24*time.Hour), now.Add(90*24*time.Hour)).
			Scan(&out.venueID, &out.venueName, &out.label)
	})
	return out, err
}

type barAuth struct {
	sessionID uuid.UUID
	venueID   uuid.UUID
	venueName string
	expiresAt time.Time
	refreshed bool
}

func authenticateBar(ctx context.Context, d *db.DB, token string) (barAuth, error) {
	var out barAuth
	err := d.WithoutVenue(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT session_id, venue_id, venue_name, expires_at, refreshed FROM app_sys.authenticate_bar_session($1)", hashOf(token)).
			Scan(&out.sessionID, &out.venueID, &out.venueName, &out.expiresAt, &out.refreshed)
	})
	return out, err
}
