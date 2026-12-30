package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
)

const (
	sqlstateInsufficientPrivilege = "42501" // RLS WITH CHECK failure, missing grant, SET ROLE denied
	sqlstateInvalidTextRep        = "22P02" // malformed uuid in venue context
	sqlstateUniqueViolation       = "23505" // duplicate unique key (e.g. one venue per owner)
	sqlstateForeignKeyViolation   = "23503" // FK check failure (including deferred FK at commit)
)

// TestIsolation proves each tenant-isolation guarantee against two venues,
// A and B, seeded through WithVenue as app_user. The app pool has a single
// connection, so every subtest also runs on the same reused physical
// connection as the one before it.
func TestIsolation(t *testing.T) {
	env := dbtest.New(t, dbtest.WithIsolationFixture(), dbtest.WithMaxConns(1))
	ctx := context.Background()

	a, b := db.NewVenueID(), db.NewVenueID()
	ownerA := seedOwner(ctx, t, env, "owner-a@faro.test")
	ownerB := seedOwner(ctx, t, env, "owner-b@faro.test")
	aProbe, bProbe := uuid.NewString(), uuid.NewString()
	seedVenue(ctx, t, env.App, a, ownerA, "Venue A", aProbe, "probe-a")
	seedVenue(ctx, t, env.App, b, ownerB, "Venue B", bProbe, "probe-b")

	bBefore := venueSnapshot(ctx, t, env, b)
	aBefore := venueSnapshot(ctx, t, env, a)
	requireUnchanged := func(t *testing.T) {
		t.Helper()
		if got := venueSnapshot(ctx, t, env, b); got != bBefore {
			t.Errorf("venue B data changed:\n before: %s\n after:  %s", bBefore, got)
		}
		if got := venueSnapshot(ctx, t, env, a); got != aBefore {
			t.Errorf("venue A data changed:\n before: %s\n after:  %s", aBefore, got)
		}
	}

	t.Run("select_sees_only_own_venue", func(t *testing.T) {
		withVenue(ctx, t, env.App, a, func(tx pgx.Tx) error {
			venues := queryStrings(ctx, t, tx, "SELECT id::text FROM venues ORDER BY id")
			if len(venues) != 1 || venues[0] != a.String() {
				t.Errorf("venues visible to A = %v, want only [%s]", venues, a)
			}
			probes := queryStrings(ctx, t, tx, "SELECT venue_id::text FROM isolation_probe")
			if len(probes) != 1 || probes[0] != a.String() {
				t.Errorf("isolation_probe venue_ids visible to A = %v, want only [%s]", probes, a)
			}
			return nil
		})
	})

	t.Run("select_other_venue_by_id_returns_no_rows", func(t *testing.T) {
		withVenue(ctx, t, env.App, a, func(tx pgx.Tx) error {
			var name string
			if err := tx.QueryRow(ctx, "SELECT name FROM venues WHERE id = $1", b).Scan(&name); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("A selecting venue B by id: err = %v (name %q), want pgx.ErrNoRows", err, name)
			}
			var label string
			if err := tx.QueryRow(ctx, "SELECT label FROM isolation_probe WHERE id = $1", bProbe).Scan(&label); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("A selecting B's probe by id: err = %v (label %q), want pgx.ErrNoRows", err, label)
			}
			return nil
		})
	})

	t.Run("update_other_venue_affects_zero_rows", func(t *testing.T) {
		withVenue(ctx, t, env.App, a, func(tx pgx.Tx) error {
			requireRowsAffected(ctx, t, tx, 0, "UPDATE venues SET name = 'hijacked' WHERE id = $1", b)
			requireRowsAffected(ctx, t, tx, 0, "UPDATE isolation_probe SET label = 'hijacked' WHERE venue_id = $1", b)
			return nil
		})
		requireUnchanged(t)
	})

	t.Run("delete_other_venue_affects_zero_rows", func(t *testing.T) {
		withVenue(ctx, t, env.App, a, func(tx pgx.Tx) error {
			requireRowsAffected(ctx, t, tx, 0, "DELETE FROM isolation_probe WHERE venue_id = $1", b)
			requireRowsAffected(ctx, t, tx, 0, "DELETE FROM isolation_probe WHERE id = $1", bProbe)
			return nil
		})
		requireUnchanged(t)
	})

	t.Run("insert_for_other_venue_rejected", func(t *testing.T) {
		err := env.App.WithVenue(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO isolation_probe (id, venue_id, label) VALUES ($1, $2, 'smuggled')", uuid.NewString(), b)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
		requireUnchanged(t)
	})

	t.Run("update_moving_row_to_other_venue_rejected", func(t *testing.T) {
		err := env.App.WithVenue(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE isolation_probe SET venue_id = $1 WHERE id = $2", b, aProbe)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
		requireUnchanged(t)
	})

	t.Run("create_venue_with_foreign_id_rejected", func(t *testing.T) {
		foreignOwner := seedOwner(ctx, t, env, "foreign-venue@faro.test")
		err := env.App.WithVenue(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO venues (id, owner_id, name) VALUES ($1, $2, 'Foreign')", db.NewVenueID(), foreignOwner)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
	})

	t.Run("without_venue_sees_nothing_and_cannot_write", func(t *testing.T) {
		withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
			if n := count(ctx, t, tx, "venues"); n != 0 {
				t.Errorf("venues visible without venue = %d, want 0", n)
			}
			if n := count(ctx, t, tx, "isolation_probe"); n != 0 {
				t.Errorf("isolation_probe visible without venue = %d, want 0", n)
			}
			requireRowsAffected(ctx, t, tx, 0, "UPDATE isolation_probe SET label = label || '-x'")
			requireRowsAffected(ctx, t, tx, 0, "DELETE FROM isolation_probe")
			return nil
		})
		orphanOwner := seedOwner(ctx, t, env, "orphan-venue@faro.test")
		err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO venues (id, owner_id, name) VALUES ($1, $2, 'Orphan')", db.NewVenueID(), orphanOwner)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
		err = env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO isolation_probe (id, venue_id, label) VALUES ($1, $2, 'orphan')", uuid.NewString(), a)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
		requireUnchanged(t)
	})

	t.Run("malformed_context_fails_closed", func(t *testing.T) {
		for _, table := range []string{"venues", "isolation_probe"} {
			err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('app.current_venue_id', 'not-a-uuid', true)"); err != nil {
					return err
				}
				var n int64
				return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
			})
			requireSQLState(t, err, sqlstateInvalidTextRep)
		}
	})

	t.Run("context_does_not_leak_after_commit", func(t *testing.T) {
		pid := backendPIDInVenue(ctx, t, env.App, a, nil)
		requireNoVenueContext(ctx, t, env.App, pid)
	})

	t.Run("context_does_not_leak_after_rollback", func(t *testing.T) {
		pid := backendPIDInVenue(ctx, t, env.App, a, errForcedRollback)
		requireNoVenueContext(ctx, t, env.App, pid)
	})

	t.Run("without_venue_ignores_session_level_context", func(t *testing.T) {
		// Simulate a forbidden session-level setting left on the (single)
		// pooled connection, then make sure WithoutVenue does not see it.
		withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT set_config('app.current_venue_id', $1, false)", a.String())
			return err
		})
		t.Cleanup(func() {
			withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "SELECT set_config('app.current_venue_id', '', false)")
				return err
			})
		})
		withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
			if n := count(ctx, t, tx, "venues"); n != 0 {
				t.Errorf("WithoutVenue saw %d venue(s) through a session-level setting, want 0", n)
			}
			return nil
		})
	})

	t.Run("zero_venue_id_rejected_before_sql", func(t *testing.T) {
		called := false
		err := env.App.WithVenue(ctx, db.VenueID{}, func(pgx.Tx) error {
			called = true
			return nil
		})
		if !errors.Is(err, db.ErrNoVenue) {
			t.Errorf("WithVenue(zero) error = %v, want ErrNoVenue", err)
		}
		if called {
			t.Error("WithVenue(zero) called fn")
		}
		err = env.App.WithVenue(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT $1::uuid", db.VenueID{})
			return err
		})
		if !errors.Is(err, db.ErrNoVenue) {
			t.Errorf("zero VenueID as query argument: error = %v, want ErrNoVenue", err)
		}
	})

	t.Run("definer_function_resolves_cross_venue", func(t *testing.T) {
		withoutVenue(ctx, t, env.App, func(tx pgx.Tx) error {
			var got *string
			if err := tx.QueryRow(ctx, "SELECT app_sys.probe_venue_by_label($1)::text", "probe-b").Scan(&got); err != nil {
				t.Fatalf("app_sys.probe_venue_by_label: %v", err)
			}
			if got == nil || *got != b.String() {
				t.Errorf("probe_venue_by_label('probe-b') = %v, want %s", deref(got), b)
			}
			if n := count(ctx, t, tx, "isolation_probe"); n != 0 {
				t.Errorf("direct isolation_probe read without venue = %d rows, want 0", n)
			}
			return nil
		})
	})

	t.Run("app_user_cannot_assume_definer", func(t *testing.T) {
		for _, role := range []string{"app_definer", "app_migrator"} {
			err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "SET LOCAL ROLE "+role)
				return err
			})
			requireSQLState(t, err, sqlstateInsufficientPrivilege)
		}
	})

	t.Run("venue_delete_not_permitted", func(t *testing.T) {
		err := env.App.WithVenue(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "DELETE FROM venues WHERE id = $1", a)
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
		requireUnchanged(t)
	})

	t.Run("app_user_cannot_access_auth_tables_directly", func(t *testing.T) {
		tokenHash := make([]byte, 32)
		statements := []struct {
			name string
			sql  string
			args []any
		}{
			{"select_owners", "SELECT id FROM public.owners", nil},
			{"insert_owners", "INSERT INTO public.owners (id, email, password_hash) VALUES ($1, 'hack@faro.test', 'x')", []any{uuid.New()}},
			{"update_owners", "UPDATE public.owners SET password_hash = 'x'", nil},
			{"delete_owners", "DELETE FROM public.owners", nil},
			{"select_owner_sessions", "SELECT id FROM public.owner_sessions", nil},
			{"insert_owner_sessions", "INSERT INTO public.owner_sessions (id, owner_id, token_hash, expires_at, absolute_expires_at) VALUES ($1, $2, $3, now() + interval '1 day', now() + interval '7 days')", []any{uuid.New(), ownerA, tokenHash}},
			{"update_owner_sessions", "UPDATE public.owner_sessions SET expires_at = now()", nil},
			{"delete_owner_sessions", "DELETE FROM public.owner_sessions", nil},
		}
		for _, tc := range statements {
			t.Run("with_venue_"+tc.name, func(t *testing.T) {
				err := env.App.WithVenue(ctx, a, func(tx pgx.Tx) error {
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

	t.Run("app_user_cannot_call_operator_functions", func(t *testing.T) {
		err := env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT app_sys.create_owner($1, $2, $3)", uuid.New(), "evil@faro.test", "hash")
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)

		err = env.App.WithoutVenue(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT app_sys.reset_owner_password($1, $2)", "owner-a@faro.test", "new-hash")
			return err
		})
		requireSQLState(t, err, sqlstateInsufficientPrivilege)
	})

	t.Run("venues_enforces_one_venue_per_owner_and_allows_duplicate_names", func(t *testing.T) {
		secondForA := db.NewVenueID()
		err := env.App.WithVenue(ctx, secondForA, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, $3)", secondForA, ownerA, "Second Venue For A")
			return err
		})
		requireSQLState(t, err, sqlstateUniqueViolation)

		ownerC := seedOwner(ctx, t, env, "owner-c@faro.test")
		venueC := db.NewVenueID()
		withVenue(ctx, t, env.App, venueC, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, $3)", venueC, ownerC, "Venue A")
			return err
		})
		requireUnchanged(t)
	})

	t.Run("deferred_owner_fk_still_enforced_at_commit", func(t *testing.T) {
		ghostVenue := db.NewVenueID()
		ghostOwner := uuid.New()
		err := env.App.WithVenue(ctx, ghostVenue, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET CONSTRAINTS public.venues_owner_id_fkey DEFERRED"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, 'Ghost Venue')", ghostVenue, ghostOwner)
			return err
		})
		requireSQLState(t, err, sqlstateForeignKeyViolation)

		var leftover int64
		if err := env.Admin.QueryRow(ctx, "SELECT count(*) FROM public.venues WHERE id = $1", ghostVenue).Scan(&leftover); err != nil {
			t.Fatalf("check ghost venue: %v", err)
		}
		if leftover != 0 {
			t.Errorf("ghost venue persisted after failed deferred FK commit: count = %d, want 0", leftover)
		}
	})
}

var errForcedRollback = errors.New("forced rollback")

func seedOwner(ctx context.Context, t *testing.T, env *dbtest.Env, email string) uuid.UUID {
	t.Helper()
	conn, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect as app_migrator to seed owner %s: %v", email, err)
	}
	defer conn.Close(context.Background())

	ownerID := uuid.New()
	var got uuid.UUID
	if err := conn.QueryRow(ctx, "SELECT app_sys.create_owner($1, $2, $3)", ownerID, email, "$argon2id$test-placeholder").Scan(&got); err != nil {
		t.Fatalf("seed owner %s: %v", email, err)
	}
	return got
}

func seedVenue(ctx context.Context, t *testing.T, d *db.DB, venue db.VenueID, ownerID uuid.UUID, name, probeID, label string) {
	t.Helper()
	withVenue(ctx, t, d, venue, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO venues (id, owner_id, name) VALUES ($1, $2, $3)", venue, ownerID, name); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO isolation_probe (id, venue_id, label) VALUES ($1, $2, $3)", probeID, venue, label)
		return err
	})
}

// venueSnapshot reads a venue and its probes as the superuser (outside RLS).
func venueSnapshot(ctx context.Context, t *testing.T, env *dbtest.Env, venue db.VenueID) string {
	t.Helper()
	var s string
	err := env.Admin.QueryRow(ctx, `
		SELECT v.id::text || '|' || v.name || '|' ||
		       COALESCE(string_agg(p.id::text || '=' || p.label, ',' ORDER BY p.id), '')
		FROM venues v
		LEFT JOIN isolation_probe p ON p.venue_id = v.id
		WHERE v.id = $1
		GROUP BY v.id, v.name`, venue).Scan(&s)
	if err != nil {
		t.Fatalf("snapshot venue %s: %v", venue, err)
	}
	return s
}

// backendPIDInVenue opens a venue transaction, records the backend PID and
// ends the transaction with commit (fnErr nil) or rollback (fnErr non-nil).
func backendPIDInVenue(ctx context.Context, t *testing.T, d *db.DB, venue db.VenueID, fnErr error) int32 {
	t.Helper()
	var pid int32
	err := d.WithVenue(ctx, venue, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return err
		}
		if n := count(ctx, t, tx, "venues"); n != 1 {
			t.Errorf("venues visible inside venue transaction = %d, want 1", n)
		}
		return fnErr
	})
	if !errors.Is(err, fnErr) {
		t.Fatalf("WithVenue error = %v, want %v", err, fnErr)
	}
	return pid
}

// requireNoVenueContext asserts that the next transaction runs on the same
// physical connection and carries no venue context.
func requireNoVenueContext(ctx context.Context, t *testing.T, d *db.DB, wantPID int32) {
	t.Helper()
	withoutVenue(ctx, t, d, func(tx pgx.Tx) error {
		var pid int32
		var setting *string
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid(), current_setting('app.current_venue_id', true)").Scan(&pid, &setting); err != nil {
			return err
		}
		if pid != wantPID {
			t.Fatalf("follow-up transaction ran on backend %d, want reused backend %d (pool must have MaxConns=1)", pid, wantPID)
		}
		if setting != nil && *setting != "" {
			t.Errorf("app.current_venue_id leaked into next transaction: %q", *setting)
		}
		if n := count(ctx, t, tx, "venues"); n != 0 {
			t.Errorf("venues visible after venue transaction ended = %d, want 0", n)
		}
		return nil
	})
}

func withVenue(ctx context.Context, t *testing.T, d *db.DB, venue db.VenueID, fn func(pgx.Tx) error) {
	t.Helper()
	if err := d.WithVenue(ctx, venue, fn); err != nil {
		t.Fatalf("WithVenue: %v", err)
	}
}

func withoutVenue(ctx context.Context, t *testing.T, d *db.DB, fn func(pgx.Tx) error) {
	t.Helper()
	if err := d.WithoutVenue(ctx, fn); err != nil {
		t.Fatalf("WithoutVenue: %v", err)
	}
}

func count(ctx context.Context, t *testing.T, tx pgx.Tx, table string) int64 {
	t.Helper()
	var n int64
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func queryStrings(ctx context.Context, t *testing.T, tx pgx.Tx, sql string, args ...any) []string {
	t.Helper()
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return out
}

func requireRowsAffected(ctx context.Context, t *testing.T, tx pgx.Tx, want int64, sql string, args ...any) {
	t.Helper()
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	if got := tag.RowsAffected(); got != want {
		t.Errorf("%s: rows affected = %d, want %d", sql, got, want)
	}
}

func requireSQLState(t *testing.T, err error, want string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error = %v, want PostgreSQL error with SQLSTATE %s", err, want)
	}
	if pgErr.Code != want {
		t.Fatalf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, want)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<NULL>"
	}
	return *s
}
