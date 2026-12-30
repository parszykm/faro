//go:build managed

package db_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/migrations"
)

const managedTestTimeout = 30 * time.Second

func requireManagedEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s is not set (required for -tags managed verification)", name)
	}
	return v
}

func managedContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), managedTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

func TestManaged_VerifyRuntimeRole(t *testing.T) {
	appURL := requireManagedEnv(t, "MANAGED_DATABASE_URL")
	migURL := requireManagedEnv(t, "MANAGED_MIGRATION_URL")
	ctx := managedContext(t)

	t.Run("app_user_accepted", func(t *testing.T) {
		d, err := db.Open(ctx, appURL)
		if err != nil {
			t.Fatalf("open app_user pool: %v", err)
		}
		defer d.Close()

		if err := d.VerifyRuntimeRole(ctx); err != nil {
			t.Fatalf("VerifyRuntimeRole as app_user: %v", err)
		}
	})

	t.Run("app_migrator_rejected", func(t *testing.T) {
		d, err := db.Open(ctx, migURL)
		if err != nil {
			t.Fatalf("open app_migrator pool: %v", err)
		}
		defer d.Close()

		if err := d.VerifyRuntimeRole(ctx); !errors.Is(err, db.ErrUnsafeRole) {
			t.Fatalf("VerifyRuntimeRole as app_migrator error = %v, want ErrUnsafeRole", err)
		}
	})
}

func TestManaged_CatalogClean(t *testing.T) {
	adminURL := requireManagedEnv(t, "MANAGED_ADMIN_URL")
	ctx := managedContext(t)

	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect MANAGED_ADMIN_URL: %v", err)
	}
	defer conn.Close(context.Background())

	violations, err := dbtest.CatalogViolations(ctx, conn)
	if err != nil {
		t.Fatalf("CatalogViolations: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("managed schema has %d isolation violation(s):\n  %s", len(violations), strings.Join(violations, "\n  "))
	}
}

func TestManaged_RLSIsolation(t *testing.T) {
	appURL := requireManagedEnv(t, "MANAGED_DATABASE_URL")
	ctx := managedContext(t)

	appDB, err := db.Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app_user pool: %v", err)
	}
	defer appDB.Close()

	venueA := db.NewVenueID()
	venueB := db.NewVenueID()
	probeOwner := uuid.New()
	errRollback := errors.New("intentional rollback")

	err = appDB.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET CONSTRAINTS public.venues_owner_id_fkey DEFERRED"); err != nil {
			return fmt.Errorf("defer owner fk: %w", err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, $3)", venueA, probeOwner, "Managed Isolation Probe"); err != nil {
			return fmt.Errorf("insert as venue A: %w", err)
		}

		var count int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.venues WHERE id = $1", venueA).Scan(&count); err != nil {
			return fmt.Errorf("select as venue A: %w", err)
		}
		if count != 1 {
			return fmt.Errorf("venue A count under venue A = %d, want 1", count)
		}

		if _, err := tx.Exec(ctx, "SELECT set_config('app.current_venue_id', $1, true)", venueB.String()); err != nil {
			return fmt.Errorf("switch venue context to B: %w", err)
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.venues WHERE id = $1", venueA).Scan(&count); err != nil {
			return fmt.Errorf("select venue A under venue B: %w", err)
		}
		if count != 0 {
			return fmt.Errorf("venue A visible under venue B: count = %d, want 0", count)
		}

		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("WithVenue error = %v, want intentional rollback", err)
	}

	// Confirm rollback left no probe data behind.
	var leftover int
	err = appDB.WithVenue(ctx, venueA, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM public.venues WHERE id = $1", venueA).Scan(&leftover)
	})
	if err != nil {
		t.Fatalf("verify rollback: %v", err)
	}
	if leftover != 0 {
		t.Fatalf("rolled-back venue still present: count = %d, want 0", leftover)
	}
}

func TestManaged_FixtureDefinerOwnership(t *testing.T) {
	migURL := requireManagedEnv(t, "MANAGED_MIGRATION_URL")
	ctx := managedContext(t)

	conn, err := pgx.Connect(ctx, migURL)
	if err != nil {
		t.Fatalf("connect MANAGED_MIGRATION_URL: %v", err)
	}
	defer conn.Close(context.Background())

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer tx.Rollback(context.Background())

	if _, err := tx.Exec(ctx, dbtest.IsolationFixtureSQL()); err != nil {
		t.Fatalf("apply isolation fixture as app_migrator: %v", err)
	}

	var owner string
	err = tx.QueryRow(ctx, `
		SELECT pg_get_userbyid(p.proowner)
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'app_sys'
		  AND p.proname = 'probe_venue_by_label'`).Scan(&owner)
	if err != nil {
		t.Fatalf("query fixture function owner: %v", err)
	}
	if owner != "app_definer" {
		t.Fatalf("app_sys.probe_venue_by_label owner = %q, want %q", owner, "app_definer")
	}

	violations, err := dbtest.CatalogViolations(ctx, tx)
	if err != nil {
		t.Fatalf("CatalogViolations with fixture: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("fixture introduced isolation violation(s):\n  %s", strings.Join(violations, "\n  "))
	}

	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback fixture tx: %v", err)
	}

	var regclass *string
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.isolation_probe')::text").Scan(&regclass); err != nil {
		t.Fatalf("check fixture cleanup: %v", err)
	}
	if regclass != nil {
		t.Fatalf("fixture table still exists after rollback: %s", *regclass)
	}
}

// TestManaged_RoleDrift alters cluster roles, so it runs only when
// MANAGED_SUPERUSER_URL is set (the throwaway CI container, never Neon).
func TestManaged_RoleDrift(t *testing.T) {
	suURL := os.Getenv("MANAGED_SUPERUSER_URL")
	if suURL == "" {
		t.Skip("MANAGED_SUPERUSER_URL is not set; skipping cluster-role drift tests")
	}
	adminURL := requireManagedEnv(t, "MANAGED_ADMIN_URL")
	ctx := managedContext(t)

	suConn, err := pgx.Connect(ctx, suURL)
	if err != nil {
		t.Fatalf("connect MANAGED_SUPERUSER_URL: %v", err)
	}
	t.Cleanup(func() { _ = suConn.Close(context.Background()) })

	adminConn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect MANAGED_ADMIN_URL: %v", err)
	}
	t.Cleanup(func() { _ = adminConn.Close(context.Background()) })

	// Registered after suConn.Close so LIFO cleanup restores roles while
	// suConn is still open.
	t.Cleanup(func() {
		restoreCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := suConn.Exec(restoreCtx, migrations.BootstrapRoles()); err != nil {
			t.Errorf("restore roles via superuser: %v", err)
		}
	})

	t.Run("superuser_only_drift_errors_for_admin_and_fixes_for_superuser", func(t *testing.T) {
		if _, err := suConn.Exec(ctx, "ALTER ROLE app_user BYPASSRLS"); err != nil {
			t.Fatalf("inject BYPASSRLS drift: %v", err)
		}

		// Managed admin lacks privilege to strip BYPASSRLS and must get a clear
		// error naming both the role and the drifted attribute.
		_, err := adminConn.Exec(ctx, migrations.BootstrapRoles())
		if err == nil {
			t.Fatal("expected BootstrapRoles as managed admin to fail on BYPASSRLS drift, got nil")
		}
		if !strings.Contains(err.Error(), "app_user") || !strings.Contains(err.Error(), "BYPASSRLS") {
			t.Fatalf("admin drift error = %q, want role 'app_user' and attribute 'BYPASSRLS'", err.Error())
		}

		// Superuser run corrects the drift cleanly.
		if _, err := suConn.Exec(ctx, migrations.BootstrapRoles()); err != nil {
			t.Fatalf("BootstrapRoles as superuser failed to fix drift: %v", err)
		}

		var bypass bool
		if err := suConn.QueryRow(ctx, "SELECT rolbypassrls FROM pg_roles WHERE rolname = 'app_user'").Scan(&bypass); err != nil {
			t.Fatalf("query app_user rolbypassrls: %v", err)
		}
		if bypass {
			t.Fatal("app_user still has BYPASSRLS after superuser BootstrapRoles")
		}
	})

	t.Run("createrole_fixable_drift_corrected_by_admin", func(t *testing.T) {
		if _, err := suConn.Exec(ctx, "ALTER ROLE app_definer LOGIN"); err != nil {
			t.Fatalf("inject LOGIN drift on app_definer: %v", err)
		}

		if _, err := adminConn.Exec(ctx, migrations.BootstrapRoles()); err != nil {
			t.Fatalf("BootstrapRoles as managed admin failed to fix LOGIN drift: %v", err)
		}

		var canLogin bool
		if err := adminConn.QueryRow(ctx, "SELECT rolcanlogin FROM pg_roles WHERE rolname = 'app_definer'").Scan(&canLogin); err != nil {
			t.Fatalf("query app_definer rolcanlogin: %v", err)
		}
		if canLogin {
			t.Fatal("app_definer still has LOGIN after managed admin BootstrapRoles")
		}
	})

	t.Run("membership_granted_by_other_role_errors_for_admin", func(t *testing.T) {
		if _, err := suConn.Exec(ctx, "GRANT app_definer TO app_user"); err != nil {
			t.Fatalf("inject membership drift: %v", err)
		}

		// REVOKE of another role's grant only warns, so the script must notice
		// that the membership survived.
		_, err := adminConn.Exec(ctx, migrations.BootstrapRoles())
		if err == nil {
			t.Fatal("expected BootstrapRoles as managed admin to fail on superuser-granted membership, got nil")
		}
		if !strings.Contains(err.Error(), "app_user") || !strings.Contains(err.Error(), "app_definer") {
			t.Fatalf("membership drift error = %q, want roles 'app_user' and 'app_definer'", err.Error())
		}

		if _, err := suConn.Exec(ctx, migrations.BootstrapRoles()); err != nil {
			t.Fatalf("BootstrapRoles as superuser failed to fix membership drift: %v", err)
		}
	})

	t.Run("leftover_admin_grant_revoked_on_rerun", func(t *testing.T) {
		// Simulates a run interrupted between CREATE DATABASE and REVOKE.
		if _, err := adminConn.Exec(ctx, "GRANT app_migrator TO CURRENT_USER"); err != nil {
			t.Fatalf("inject leftover grant: %v", err)
		}

		pw := strings.Repeat("x", db.MinBootstrapPasswordLen)
		if err := db.Bootstrap(ctx, db.BootstrapConfig{
			AdminDSN:         adminURL,
			MigratorPassword: pw,
			AppUserPassword:  pw,
		}); err != nil {
			t.Fatalf("Bootstrap rerun: %v", err)
		}

		var canSet bool
		if err := adminConn.QueryRow(ctx, "SELECT pg_has_role(current_user, 'app_migrator', 'SET')").Scan(&canSet); err != nil {
			t.Fatalf("query admin membership: %v", err)
		}
		if canSet {
			t.Fatal("admin can still SET ROLE app_migrator after Bootstrap rerun")
		}
	})

	t.Run("database_owner_mismatch_rejected", func(t *testing.T) {
		const wrongDB = "faro_wrong_owner"
		if _, err := suConn.Exec(ctx, "DROP DATABASE IF EXISTS "+wrongDB+" WITH (FORCE)"); err != nil {
			t.Fatalf("clean up %s: %v", wrongDB, err)
		}
		if _, err := suConn.Exec(ctx, "CREATE DATABASE "+wrongDB); err != nil {
			t.Fatalf("create %s: %v", wrongDB, err)
		}
		t.Cleanup(func() {
			dropCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := suConn.Exec(dropCtx, "DROP DATABASE IF EXISTS "+wrongDB+" WITH (FORCE)"); err != nil {
				t.Errorf("drop %s: %v", wrongDB, err)
			}
		})

		pw := strings.Repeat("x", db.MinBootstrapPasswordLen)
		err := db.Bootstrap(ctx, db.BootstrapConfig{
			AdminDSN:         adminURL,
			MigratorPassword: pw,
			AppUserPassword:  pw,
			DatabaseName:     wrongDB,
		})
		if err == nil {
			t.Fatalf("expected Bootstrap to fail for %s owned by postgres, got nil", wrongDB)
		}
		if !strings.Contains(err.Error(), wrongDB) || !strings.Contains(err.Error(), "owner") {
			t.Fatalf("owner mismatch error = %q, want database name and owner", err.Error())
		}
	})
}
