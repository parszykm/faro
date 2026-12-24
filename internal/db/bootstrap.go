package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/migrations"
)

const (
	// MinBootstrapPasswordLen is the minimum accepted password length for
	// managed-Postgres login roles.
	MinBootstrapPasswordLen = 32

	// DefaultDatabaseName is the application database created by Bootstrap.
	DefaultDatabaseName = "faro"

	bootstrapLockKey int64 = 0x6661726f // "faro"
	revokeTimeout          = 10 * time.Second
)

// ErrInvalidDSN is returned when a PostgreSQL connection string cannot be
// parsed. Raw pgx parse errors are discarded so credentials in malformed DSNs
// cannot leak into logs or stderr.
var ErrInvalidDSN = errors.New("db: invalid dsn")

// BootstrapConfig holds the inputs for preparing a managed PostgreSQL server.
type BootstrapConfig struct {
	AdminDSN         string
	MigratorPassword string
	AppUserPassword  string
	DatabaseName     string // defaults to DefaultDatabaseName ("faro")
}

// Bootstrap creates or re-asserts Faro's three-role isolation model, sets
// passwords for app_migrator and app_user inside the same transaction (as
// required by managed providers such as Neon), and ensures the application
// database exists and is owned by app_migrator.
//
// It is safe to re-run; re-running with new passwords rotates them. Passwords
// and DSNs are never included in returned errors.
func Bootstrap(ctx context.Context, cfg BootstrapConfig) error {
	if strings.TrimSpace(cfg.AdminDSN) == "" {
		return fmt.Errorf("db: bootstrap: %w (empty admin dsn)", ErrInvalidDSN)
	}
	if err := validateBootstrapPassword("APP_MIGRATOR_PASSWORD", cfg.MigratorPassword); err != nil {
		return err
	}
	if err := validateBootstrapPassword("APP_USER_PASSWORD", cfg.AppUserPassword); err != nil {
		return err
	}

	dbName := cfg.DatabaseName
	if dbName == "" {
		dbName = DefaultDatabaseName
	}

	// Parse first and discard raw pgx ParseConfigError details so a malformed
	// DSN cannot leak embedded credentials.
	connCfg, err := pgx.ParseConfig(cfg.AdminDSN)
	if err != nil {
		return fmt.Errorf("db: bootstrap: %w", ErrInvalidDSN)
	}

	conn, err := pgx.ConnectConfig(ctx, connCfg)
	if err != nil {
		return fmt.Errorf("db: bootstrap: connect: %w", err)
	}
	defer conn.Close(context.Background())

	if err := bootstrapRolesAndPasswords(ctx, conn, cfg.MigratorPassword, cfg.AppUserPassword); err != nil {
		return err
	}
	if err := ensureDatabase(ctx, conn, dbName); err != nil {
		return err
	}
	return nil
}

func validateBootstrapPassword(name, pw string) error {
	if utf8.RuneCountInString(pw) < MinBootstrapPasswordLen {
		return fmt.Errorf("db: bootstrap: %s must be at least %d characters", name, MinBootstrapPasswordLen)
	}
	if strings.ContainsRune(pw, 0) {
		return fmt.Errorf("db: bootstrap: %s must not contain NUL bytes", name)
	}
	return nil
}

func bootstrapRolesAndPasswords(ctx context.Context, conn *pgx.Conn, migratorPW, appUserPW string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("db: bootstrap: begin: %w", err)
	}
	defer tx.Rollback(context.Background())

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", bootstrapLockKey); err != nil {
		return fmt.Errorf("db: bootstrap: lock: %w", err)
	}
	if _, err := tx.Exec(ctx, migrations.BootstrapRoles()); err != nil {
		return fmt.Errorf("db: bootstrap: roles: %w", err)
	}
	if err := setRolePassword(ctx, tx, "app_migrator", migratorPW); err != nil {
		return err
	}
	if err := setRolePassword(ctx, tx, "app_user", appUserPW); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("db: bootstrap: commit roles: %w", err)
	}
	return nil
}

// setRolePassword quotes password through Postgres format('%L') via a
// transaction-local setting so ALTER ROLE never interpolates credentials into
// Go-assembled SQL text.
func setRolePassword(ctx context.Context, tx pgx.Tx, role, password string) error {
	if _, err := tx.Exec(ctx,
		"SELECT set_config('faro.bootstrap_role', $1, true), set_config('faro.bootstrap_password', $2, true)",
		role, password,
	); err != nil {
		return fmt.Errorf("db: bootstrap: stage password for %s: %w", role, err)
	}
	if _, err := tx.Exec(ctx, `
		DO $$
		BEGIN
			EXECUTE format(
				'ALTER ROLE %I PASSWORD %L',
				current_setting('faro.bootstrap_role'),
				current_setting('faro.bootstrap_password')
			);
		END
		$$;`); err != nil {
		return fmt.Errorf("db: bootstrap: set password for %s: %w", role, err)
	}
	if _, err := tx.Exec(ctx,
		"SELECT set_config('faro.bootstrap_role', '', true), set_config('faro.bootstrap_password', '', true)",
	); err != nil {
		return fmt.Errorf("db: bootstrap: clear staged password for %s: %w", role, err)
	}
	return nil
}

func ensureDatabase(ctx context.Context, conn *pgx.Conn, dbName string) (retErr error) {
	var owner string
	err := conn.QueryRow(ctx, `
		SELECT pg_get_userbyid(datdba)
		FROM pg_database
		WHERE datname = $1`, dbName).Scan(&owner)
	if err == nil {
		if owner != "app_migrator" {
			return fmt.Errorf("db: bootstrap: database %q exists with owner %q, want %q", dbName, owner, "app_migrator")
		}
		// Clear a temporary grant left behind by an interrupted earlier run.
		// Without one, Postgres only raises a warning.
		if _, err := conn.Exec(ctx, "REVOKE app_migrator FROM CURRENT_USER"); err != nil {
			return fmt.Errorf("db: bootstrap: revoke leftover app_migrator grant: %w", err)
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("db: bootstrap: check database %q: %w", dbName, err)
	}

	// Non-superuser CREATEROLE admins cannot assign OWNER app_migrator until
	// they can SET ROLE app_migrator. Grant it only around CREATE DATABASE and
	// always revoke it afterwards.
	if _, err := conn.Exec(ctx, "GRANT app_migrator TO CURRENT_USER"); err != nil {
		return fmt.Errorf("db: bootstrap: grant app_migrator: %w", err)
	}
	defer func() {
		revokeCtx, cancel := context.WithTimeout(context.Background(), revokeTimeout)
		defer cancel()
		if _, rerr := conn.Exec(revokeCtx, "REVOKE app_migrator FROM CURRENT_USER"); rerr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("db: bootstrap: revoke app_migrator: %w", rerr))
		}
	}()

	createSQL := "CREATE DATABASE " + pgx.Identifier{dbName}.Sanitize() + " OWNER app_migrator"
	if _, err := conn.Exec(ctx, createSQL); err != nil {
		return fmt.Errorf("db: bootstrap: create database %q: %w", dbName, err)
	}
	return nil
}
