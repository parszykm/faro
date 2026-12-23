// Package dbtest gives integration tests a fresh, fully migrated PostgreSQL
// database per call, connected as the runtime role app_user.
//
// It needs TEST_DATABASE_URL: a superuser DSN in URL form (for local
// development, `make db-up` provides one on 127.0.0.1:54329). Without it the
// test fails loudly; under `go test -short` integration tests are skipped.
//
// Role DSNs are derived from the admin DSN by swapping user and database and
// carry no password, so the server must use trust (or equivalent) auth for
// app_migrator and app_user, as local Docker and CI do.
package dbtest

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/migrations"
)

// EnvVar names the admin DSN environment variable.
const EnvVar = "TEST_DATABASE_URL"

// bootstrapLockKey serializes role bootstrap across parallel test packages
// (roles are cluster-wide and CREATE ROLE has no IF NOT EXISTS).
const bootstrapLockKey int64 = 0x6661726f // "faro"

const setupTimeout = 60 * time.Second

//go:embed testdata/fixture.sql
var isolationFixtureSQL string

// IsolationFixtureSQL returns the embedded test-only isolation fixture SQL
// (testdata/fixture.sql) so managed verification tests can apply and roll it
// back without duplicating the script.
func IsolationFixtureSQL() string {
	return isolationFixtureSQL
}

// Env is one throwaway test database.
type Env struct {
	// App is the runtime pool, connected as app_user (subject to forced RLS).
	App *db.DB
	// Admin is a superuser pool on the test database, for seeding and
	// assertions outside RLS.
	Admin *pgxpool.Pool

	DBName      string
	AdminDSN    string // superuser -> test database
	MigratorDSN string // app_migrator -> test database
	AppDSN      string // app_user -> test database
}

type config struct {
	fixture  bool
	maxConns int32
}

// Option configures New.
type Option func(*config)

// WithIsolationFixture also applies testdata/fixture.sql (as app_migrator):
// the isolation_probe table and the app_sys.probe_venue_by_label example
// SECURITY DEFINER function. Off by default so tests see the production
// schema only.
func WithIsolationFixture() Option {
	return func(c *config) { c.fixture = true }
}

// WithMaxConns caps the app_user pool (for example 1, to prove that venue
// context does not leak across reuse of the same physical connection).
func WithMaxConns(n int32) Option {
	return func(c *config) { c.maxConns = n }
}

// New creates, migrates and returns a fresh test database. Everything is
// closed and the database dropped in t.Cleanup.
func New(t testing.TB, opts ...Option) *Env {
	t.Helper()

	if testing.Short() {
		t.Skip("integration test: skipped in -short mode")
	}
	adminDSN := os.Getenv(EnvVar)
	if adminDSN == "" {
		t.Fatalf("%s is not set: start local Postgres with `make db-up` and run `make test`, "+
			"or export %s=postgres://postgres@127.0.0.1:54329/postgres?sslmode=disable "+
			"(use -short to run unit tests only)", EnvVar, EnvVar)
	}

	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}

	base, err := url.Parse(adminDSN)
	if err != nil || (base.Scheme != "postgres" && base.Scheme != "postgresql") {
		t.Fatalf("%s must be a postgres:// URL, got %q", EnvVar, adminDSN)
	}

	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()

	name := "faro_test_" + randomSuffix(t)
	env := &Env{
		DBName:      name,
		AdminDSN:    withDatabase(base, nil, name),
		MigratorDSN: withDatabase(base, url.User("app_migrator"), name),
		AppDSN:      withDatabase(base, url.User("app_user"), name),
	}

	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect to %s (is `make db-up` running?): %v", EnvVar, err)
	}
	defer admin.Close(context.Background())

	bootstrapRoles(ctx, t, admin)

	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" OWNER app_migrator"); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	// Registered first, so it runs last (after the pools below are closed).
	t.Cleanup(func() { dropDatabase(t, adminDSN, name) })

	if err := db.Migrate(ctx, env.MigratorDSN); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}

	if cfg.fixture {
		applyAs(ctx, t, env.MigratorDSN, isolationFixtureSQL, "isolation fixture")
	}

	env.Admin, err = pgxpool.New(ctx, env.AdminDSN)
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	t.Cleanup(env.Admin.Close)

	env.App, err = db.Open(ctx, env.AppDSN, db.WithMaxConns(cfg.maxConns))
	if err != nil {
		t.Fatalf("open app_user pool: %v", err)
	}
	t.Cleanup(env.App.Close)
	if err := env.App.Ping(ctx); err != nil {
		t.Fatalf("app_user cannot connect to test database: %v", err)
	}

	return env
}

func bootstrapRoles(ctx context.Context, t testing.TB, admin *pgx.Conn) {
	t.Helper()
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", bootstrapLockKey); err != nil {
		t.Fatalf("acquire bootstrap lock: %v", err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", bootstrapLockKey); err != nil {
			t.Errorf("release bootstrap lock: %v", err)
		}
	}()
	// No arguments: pgx uses the simple protocol, so the multi-statement
	// script runs as-is.
	if _, err := admin.Exec(ctx, migrations.BootstrapRoles()); err != nil {
		t.Fatalf("bootstrap roles: %v", err)
	}
}

func applyAs(ctx context.Context, t testing.TB, dsn, script, what string) {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("apply %s: connect: %v", what, err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, script); err != nil {
		t.Fatalf("apply %s: %v", what, err)
	}
}

func dropDatabase(t testing.TB, adminDSN, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Errorf("drop test database %s: connect: %v", name, err)
		return
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		t.Errorf("drop test database %s: %v", name, err)
	}
}

// withDatabase returns base with the database replaced and, when user is
// non-nil, the user replaced (dropping any password).
func withDatabase(base *url.URL, user *url.Userinfo, dbName string) string {
	u := *base
	if user != nil {
		u.User = user
	}
	u.Path = "/" + dbName
	u.RawPath = ""
	return u.String()
}

func randomSuffix(t testing.TB) string {
	t.Helper()
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random database name: %v", err)
	}
	return hex.EncodeToString(b)
}
