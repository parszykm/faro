# Multi-tenant Isolation Baseline (F-01) Implementation Plan

## Overview

Deliver Faro's first runnable Go code: a three-role PostgreSQL setup, fail-closed forced Row Level Security on the first tenant table (`venues`), a typed Go boundary (`db.WithVenue`) that refuses to run tenant queries without a venue, a reviewable SECURITY DEFINER "system path" for the lookups that must happen before a venue is known, and an automated isolation harness (cross-venue matrix + catalog drift guard) that every downstream slice (S-01..S-05) reuses to prove zero cross-venue leakage.

## Current State Analysis

- The repository contains only `go.mod` (`module github.com/parszykm/faro`, `go 1.22.2`), `CLAUDE.md`, `AGENTS.md`, and the `context/` scaffold. `.git/` is already initialized on `main` with **no commits yet**; there is no Go source, no migrations, no Docker/compose files, no Makefile, and no CI.
- The installed Go toolchain is 1.22.2 (out of support). Current `github.com/jackc/pgx/v5` requires Go 1.25+, current `github.com/pressly/goose/v3` requires Go 1.26.0. Current stable Go is **1.27.5**; `GOTOOLCHAIN=auto` is set locally, so raising the `go` directive downloads the toolchain automatically.
- Local tooling: Docker 24 (Colima) is running; an unrelated Supabase Postgres already occupies host port `54322`. Homebrew `psql` 14 is available for manual checks.
- Upstream decisions already settled (`context/foundation/architecture.md` §3, §5; `infrastructure.md` risk register):
  - Shared database, fail-closed RLS using `NULLIF(current_setting('app.current_venue_id', true), '')::uuid`.
  - Non-superuser runtime role (named `app_user`) that cannot bypass RLS; separate migration role.
  - Transaction-local `set_config(..., true)` inside a `WithVenue` helper over `pgxpool`; session-level `SET` forbidden.
  - `pgxpool` tuning: `MaxConnIdleTime = 45s`, `MaxConnLifetime = 10m`, `HealthCheckPeriod = 30s`.
  - Topology: `cmd/server/`, `internal/db/`, top-level `migrations/`, `docker-compose.yml`.
- `context/foundation/lessons.md` and `docs/reference/contract-surfaces.md` do not exist; no prior rules to inherit.

## Desired End State

- `make db-up && make test` on a fresh checkout starts Postgres 17 locally, bootstraps the three roles, and runs a green suite that proves:
  - venue A can never read, insert into, update, or delete venue B's rows through `WithVenue`;
  - a transaction without venue context sees zero tenant rows and cannot write any;
  - venue context never leaks across pooled connection reuse (commit or rollback);
  - a zero `VenueID` is rejected in Go before any SQL runs;
  - the only way past isolation is calling a SECURITY DEFINER function owned by `app_definer`, and `app_user` cannot assume that role;
  - every table in `public` (except an explicit allowlist) has RLS enabled **and** forced with role-scoped policies — and the checker demonstrably catches a violating table.
- `bin/faro migrate` applies embedded goose migrations as `app_migrator`; `bin/faro` (serve) connects as `app_user`, pings the DB, serves an empty mux, and shuts down gracefully on SIGTERM.
- A GitHub Actions workflow runs lint + the full integration suite against a Postgres service container.
- `CLAUDE.md` and `AGENTS.md` list the real build/test commands and Go toolchain; `architecture.md` reflects the three-role model and `(*DB).WithVenue` signature.

### Key Discoveries:

- `go.mod:3` pins `go 1.22.2` — below pgx (1.25) and goose (1.26) minimums; must be raised before adding dependencies.
- PostgreSQL docs: `FORCE ROW LEVEL SECURITY` applies policies to the **table owner** too, and a SECURITY DEFINER function executes as its owner — so a definer function owned by the migration role would also see zero rows. Hence a dedicated `NOLOGIN` `app_definer` role with explicit least-privilege per-table policies (`FOR SELECT TO app_definer USING (true)` in F-01; targeted `UPDATE`/`DELETE` policies added only by slices whose definer functions need them).
- PostgreSQL grants `EXECUTE` on new functions to `PUBLIC` by default — every definer function must revoke it explicitly (and default privileges should revoke it for the migrator).
- Permissive policies OR together and follow role membership — `app_user` must never be a member of `app_definer` (or `app_migrator`), otherwise it inherits the read-all policy.
- goose reads migrations through `fs.FS` (`goose.NewProvider(goose.DialectPostgres, *sql.DB, fsys)`), so migrations embed into the binary via `//go:embed` in a top-level `migrations` package.
- Host port `54322` is occupied (Supabase container) — Faro's compose Postgres uses `54329`.

## What We're NOT Doing

- No `owners`, `lamps`, `bar_sessions`, or `active_calls` tables — each owning slice (S-01..S-05) creates them on top of this boundary.
- No real SECURITY DEFINER lookups (device-secret, pairing-code, owner-login, Undo cleanup) — only the mechanism plus one test-fixture example.
- No `/healthz`, structured JSON logging, Dockerfile, `fly.toml`, or deploy job — owned by F-02 (`deploy-health-baseline`).
- No production role provisioning or secret management on the managed Postgres provider — F-02 applies the same bootstrap SQL there.
- No authentication, sessions, HTTP routes, or middleware — S-01 onward.
- No venue DELETE privilege (PRD Non-Goal: no venue deletion in MVP).
- No testcontainers-go and no shared/truncated test database.
- No per-test template-database optimisation — fresh database per `dbtest.New` call is fast enough at this schema size.

## Implementation Approach

Build bottom-up so each phase is independently verifiable: toolchain + database roles first (verifiable with `psql`), then the schema and Go boundary (verifiable with `make migrate` + unit tests), then the integration harness that proves the boundary (the core deliverable), then the runnable binary and CI that make it continuously enforced.

Isolation is defense-in-depth:

1. **Go layer** — `VenueID` cannot be zero; tenant transactions are only reachable through `WithVenue`, which sets `app.current_venue_id` transaction-locally as its first statement.
2. **Database layer** — every tenant table `ENABLE` + `FORCE` RLS; policies are scoped to named roles (`TO app_user`, `TO app_definer`), never `PUBLIC`; a missing or empty setting resolves to `NULL` and matches nothing; a malformed setting raises a cast error.
3. **System path** — cross-venue lookups are SECURITY DEFINER functions owned by `NOLOGIN` `app_definer` with pinned `search_path`, `EXECUTE` granted only to `app_user`, returning minimal identifiers. The function list *is* the reviewable bypass surface.
4. **Drift guard** — a catalog test fails the build if any future migration violates (2) or (3).

Role model:

| Role | Login | Owns | Purpose |
|---|---|---|---|
| `app_migrator` | yes | schema objects, test/dev databases | Runs goose migrations; member of `app_definer` (needed to `ALTER FUNCTION ... OWNER TO app_definer`) |
| `app_user` | yes | nothing | Runtime role; DML on tenant tables via `TO app_user` policies; `EXECUTE` on approved definer functions only |
| `app_definer` | **no** | `app_sys` schema & SECURITY DEFINER functions | Least-privilege per-table policies for approved cross-venue system functions (`SELECT` in F-01; targeted `UPDATE`/`DELETE` added explicitly in S-02/S-04); unreachable from `app_user` |

None of the three is `SUPERUSER`, `BYPASSRLS`, or `CREATEROLE`.

## Critical Implementation Details

- **Ownership of definer functions**: in PostgreSQL 15+, `PUBLIC` lacks `CREATE` on schema `public`, so `ALTER FUNCTION ... OWNER TO app_definer` fails in `public`. Instead, `00001_rls_foundation.sql` creates a dedicated schema `app_sys AUTHORIZATION app_definer` (`GRANT USAGE ON SCHEMA app_sys TO app_user`). Create each definer function in `app_sys` as `app_migrator`, then `ALTER FUNCTION app_sys.<fn>(...) OWNER TO app_definer`, `REVOKE ALL ... FROM PUBLIC`, `GRANT EXECUTE ... TO app_user`, and always `SET search_path = pg_catalog, public`. Each table a definer function accesses needs both the minimum explicit DML privilege (e.g. `GRANT SELECT ... TO app_definer` in F-01; targeted `UPDATE`/`DELETE` added in S-02/S-04 — privileges are separate from policies) and a matching role-scoped policy (`FOR SELECT TO app_definer USING (true)` in F-01).
- **Role bootstrap concurrency**: `go test ./...` runs packages as parallel processes against one server. Role creation is cluster-wide and `CREATE ROLE` has no `IF NOT EXISTS`, so the harness must serialize bootstrap with `pg_advisory_lock` (or tolerate `duplicate_object`) — otherwise parallel packages fail intermittently.
- **Context reset proof**: the "no leak across pooled connections" test must use a pool with `MaxConns = 1` so the follow-up transaction provably reuses the same physical connection.
- **HTTP server timeouts**: set `ReadHeaderTimeout` but **not** `WriteTimeout` — S-03's SSE stream would be cut by a global write timeout.

## Phase 1: Toolchain, Repository & Local Database

### Overview

Make sure the git repository has a clean baseline ignore setup, move to a supported Go toolchain, and stand up a local Postgres 17 with the three Faro roles bootstrapped idempotently.

### Changes Required:

#### 1. Repository baseline & `.gitignore`

**File**: `.gitignore` (new), repo root (`.git/` already exists on `main`, unborn branch)

**Intent**: `/10x-implement` records commit SHAs in Progress, so the repository needs `.gitignore` in place before the first commit lands. Ignore build output and local env files.

**Contract**: Verify git worktree on `main` (re-running `git init` is harmlessly idempotent); `.gitignore` covers `bin/`, `.env`, `*.test`, `coverage.*`, `.DS_Store`. `.env.example` stays tracked.

#### 2. Go toolchain bump

**File**: `go.mod`

**Intent**: Raise the module to the current stable Go so current pgx and goose resolve without pinning to stale versions.

**Contract**: `go` directive set to `1.27.5` (via `go get go@1.27.5`); `GOTOOLCHAIN=auto` fetches the toolchain. CI (Phase 4) reads the version from `go.mod` (`go-version-file`), so `go.mod` stays the single source of truth.

#### 3. Role bootstrap SQL

**File**: `migrations/bootstrap/roles.sql` (new)

**Intent**: One idempotent, cluster-level script that creates `app_migrator`, `app_user`, `app_definer` with the attributes in the role-model table and grants `app_definer` to `app_migrator`. Reused by docker init (local), the test harness (local + CI), and F-02 (production).

**Contract**:
- Idempotent: `DO` blocks guarded by `pg_roles` lookups; re-running is a no-op. Also re-asserts attributes (`ALTER ROLE ... NOSUPERUSER NOBYPASSRLS ...`) so drift is corrected.
- Sets no passwords (local/CI use loopback trust auth; production passwords are F-02's concern).
- Does not create databases.
- Lives under `migrations/bootstrap/` so the `migrations` Go package can embed it (Phase 2), while goose's `*.sql` glob at the top level does not pick it up.

#### 4. Local Postgres

**File**: `docker-compose.yml` (new), `scripts/db/init/02-dev-database.sql` (new)

**Intent**: A reproducible local Postgres for development and tests that never touches the existing Supabase container.

**Contract**:
- Service `postgres`, image `postgres:17`, port bound to `127.0.0.1:54329:5432` (loopback only), `POSTGRES_HOST_AUTH_METHOD=trust`, named volume, `pg_isready` healthcheck.
- `/docker-entrypoint-initdb.d/` mounts `migrations/bootstrap/roles.sql` as `01-roles.sql` and `02-dev-database.sql`, which creates database `faro` `OWNER app_migrator`.

#### 5. Developer env + Makefile

**File**: `.env.example` (new), `Makefile` (new)

**Intent**: Single entry point for common commands with local defaults, so no one has to remember DSNs.

**Contract**:
- `.env.example` documents `DATABASE_URL` (app_user → `faro`), `MIGRATION_DATABASE_URL` (app_migrator → `faro`), `TEST_DATABASE_URL` (superuser admin DSN → `postgres` db on 54329), `HTTP_ADDR`.
- Makefile variables default via `?=` to those local values. Targets: `db-up` (`docker compose up -d --wait`), `db-down`, `db-psql`, `migrate`, `test` (`go test -race ./...`), `test-short`, `lint` (`gofmt -l` must be empty + `go vet ./...`), `vuln` (govulncheck via `go run`), `build`.
- `migrate`, `test` and `build` targets may reference packages that land in later phases; that's fine.

### Success Criteria:

#### Automated Verification:

- Git repository initialised and `.env` is ignored: `git rev-parse --is-inside-work-tree && git check-ignore .env`
- Module toolchain is current: `go env GOVERSION` prints `go1.27.5`
- Local database starts healthy: `make db-up`
- Three roles exist with safe attributes: `psql postgres://postgres@127.0.0.1:54329/postgres -c "select rolname, rolsuper, rolbypassrls, rolcanlogin, rolcreaterole from pg_roles where rolname like 'app\_%' order by 1"` shows `app_definer`/`app_migrator`/`app_user`, all `f` for super/bypass/createrole, `app_definer` `rolcanlogin = f`
- Bootstrap is idempotent: running `psql ... -f migrations/bootstrap/roles.sql` twice exits 0 both times
- Runtime role can connect to the dev database: `psql postgres://app_user@127.0.0.1:54329/faro -c 'select 1'`

#### Manual Verification:

- Existing Supabase container on `54322` is unaffected after `make db-up`

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 2: Tenant Boundary — Schema & `internal/db`

### Overview

Create the first migrations (shared RLS helper, hardened defaults, `venues` with forced RLS) and the Go package that is the only sanctioned way to run tenant-scoped SQL.

### Changes Required:

#### 1. Embedded migrations package

**File**: `migrations/migrations.go` (new)

**Intent**: Expose the SQL migrations and the role bootstrap script to Go code so the binary and the test harness use exactly the same SQL.

**Contract**: package `migrations` exporting an `fs.FS` rooted at the migrations directory (goose `*.sql` files only) and the bootstrap script contents (`bootstrap/roles.sql`).

#### 2. Baseline hardening migration

**File**: `migrations/00001_rls_foundation.sql` (new)

**Intent**: Shared building blocks every later tenant migration relies on.

**Contract**:
- `CREATE SCHEMA app_sys AUTHORIZATION app_definer` and `GRANT USAGE ON SCHEMA app_sys TO app_user` — dedicated namespace for `app_definer`-owned SECURITY DEFINER functions so `app_definer` never needs `CREATE` on `public`.
- `app_current_venue_id() RETURNS uuid` — `LANGUAGE sql STABLE`, SECURITY INVOKER, body `SELECT NULLIF(current_setting('app.current_venue_id', true), '')::uuid`, `SET search_path = pg_catalog`; `EXECUTE` revoked from `PUBLIC`, granted to `app_user`. All tenant policies call this one function so the fail-closed expression exists in exactly one place.
- `ALTER DEFAULT PRIVILEGES FOR ROLE app_migrator REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC` and `ALTER DEFAULT PRIVILEGES FOR ROLE app_definer REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC`.
- Goose `Down` section reverses it (including `DROP SCHEMA app_sys`).

#### 3. Venues migration

**File**: `migrations/00002_venues.sql` (new)

**Intent**: The tenant root table that every slice references; first real proof of the RLS pattern.

**Contract**:
- `venues(id uuid PRIMARY KEY, name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120), created_at timestamptz NOT NULL DEFAULT now())`. No `owner_id` yet — S-01 adds it.
- `ENABLE ROW LEVEL SECURITY` + `FORCE ROW LEVEL SECURITY`.
- Policy `venues_tenant` `FOR ALL TO app_user USING (id = app_current_venue_id()) WITH CHECK (id = app_current_venue_id())`.
- Policy `venues_definer_read` `FOR SELECT TO app_definer USING (true)`.
- Grants: `SELECT, INSERT, UPDATE` to `app_user` (no `DELETE`); `SELECT` to `app_definer`.
- Convention (documented as a header comment for future slices): venue-scoped child tables use `venue_id uuid NOT NULL REFERENCES venues(id)` as the leading index column and the same policy shape with `venue_id = app_current_venue_id()`.

#### 4. VenueID type

**File**: `internal/db/venue_id.go` (new)

**Intent**: Make "no venue" unrepresentable at call sites, so a missing tenant fails loudly instead of looking like an empty queue.

**Contract**:
- `type VenueID` (unexported UUID field, from `github.com/google/uuid`); `NewVenueID() VenueID`; `ParseVenueID(string) (VenueID, error)` rejects malformed and nil UUIDs; `String()`, `IsZero()`.
- Usable directly as a pgx query argument (e.g. via `driver.Valuer` or an explicit accessor — implementer's choice, used consistently).
- `var ErrNoVenue` sentinel.

#### 5. Pool + transaction boundary

**File**: `internal/db/db.go` (new)

**Intent**: The only sanctioned way to run tenant SQL; owns pool tuning from the infrastructure risk register.

**Contract**:
- `Open(ctx, dsn string, opts ...Option) (*DB, error)` — `pgxpool` with `MaxConnIdleTime 45s`, `MaxConnLifetime 10m`, `HealthCheckPeriod 30s`; supports functional options (including `WithMaxConns(int32)` so `dbtest` can cap the pool cleanly); `(*DB).Close()`, `(*DB).Ping(ctx)`.
- `(*DB).WithVenue(ctx, VenueID, func(pgx.Tx) error) error` — returns `ErrNoVenue` for a zero ID **without acquiring a connection**; otherwise begins a tx, runs `SELECT set_config('app.current_venue_id', $1, true)` as the first statement, then `fn`; commit on nil, rollback on error.
- `(*DB).WithoutVenue(ctx, func(pgx.Tx) error) error` — tx with no venue context; doc comment states it exists only to call approved SECURITY DEFINER functions (RLS makes direct tenant reads return nothing).
- The underlying `*pgxpool.Pool` is not exported.

#### 6. Migration runner

**File**: `internal/db/migrate.go` (new)

**Intent**: Apply embedded migrations programmatically so production (`bin/faro migrate`) and tests share one code path.

**Contract**: `Migrate(ctx, migratorDSN string) error` — opens `database/sql` via `github.com/jackc/pgx/v5/stdlib`, builds `goose.NewProvider(goose.DialectPostgres, db, migrations.FS)`, runs `Up`. Goose's version table (`goose_db_version`) is owned by `app_migrator`; `app_user` gets no grants on it.

#### 7. Unit tests

**File**: `internal/db/venue_id_test.go` (new)

**Intent**: Pin the Go-side guard without a database.

**Contract**: table tests — nil UUID, empty string, garbage, and valid UUID round-trip; `WithVenue` with a zero `VenueID` returns `ErrNoVenue` (a `*DB` with no pool is enough because the guard runs first). Runs under `-short`.

### Success Criteria:

#### Automated Verification:

- Build and lint pass: `go build ./... && make lint`
- Unit tests pass without a database: `go test -short ./internal/db/...`
- Migrations apply cleanly to the dev database: `make migrate`
- Re-running migrations is a no-op: `make migrate` (second run exits 0, no new versions)
- `venues` has forced RLS: `psql postgres://postgres@127.0.0.1:54329/faro -tAc "select relrowsecurity, relforcerowsecurity from pg_class where relname='venues'"` prints `t|t`

#### Manual Verification:

- Migration SQL reviewed: every policy names an explicit role (no implicit `PUBLIC`), and `venues` has no `DELETE` grant

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 3: Isolation Harness & Catalog Drift Guard

### Overview

Build the reusable integration harness and the tests that prove the boundary; this is the deliverable later slices depend on.

### Changes Required:

#### 1. Test database harness

**File**: `internal/dbtest/dbtest.go` (new)

**Intent**: Give every integration test a fresh, fully migrated database connected as `app_user`, behaving the same locally and in CI.

**Contract**:
- `dbtest.New(t testing.TB) *Env`. `Env` exposes `App *db.DB` (as `app_user`), an admin `*pgx.Conn` or pool on the test database (superuser, for assertions/seeding outside RLS), and the DSNs.
- Reads `TEST_DATABASE_URL` (admin DSN). If unset: `t.Skip` under `testing.Short()`, otherwise `t.Fatal` with a message naming `make db-up` and the env var — never a silent skip.
- Steps: ensure roles via embedded `roles.sql` under a `pg_advisory_lock` → `CREATE DATABASE faro_test_<random> OWNER app_migrator` → `db.Migrate` as `app_migrator` → optionally apply `testdata/fixture.sql` as `app_migrator` when `WithIsolationFixture()` is passed → open `app_user` pool. DSNs for the roles are derived from the admin DSN by swapping user and database.
- `t.Cleanup`: close pools, then `DROP DATABASE ... WITH (FORCE)`.
- Options: `WithIsolationFixture()` (opt-in so `migrate_test.go` and downstream S-01..S-05 tests get a clean production-only schema by default) and `WithMaxConns(int32)` (forwarded to `db.Open(..., db.WithMaxConns(n))` for the connection-reuse test).

#### 2. Test-only fixture

**File**: `internal/dbtest/testdata/fixture.sql` (new, embedded by `dbtest`)

**Intent**: A venue-scoped table plus one example definer function, so the harness proves the child-table policy pattern and the system path without pre-designing slice schemas. Never part of production migrations.

**Contract**:
- `isolation_probe(id uuid PK, venue_id uuid NOT NULL REFERENCES venues(id), label text NOT NULL UNIQUE)`, index leading on `venue_id`, ENABLE + FORCE RLS, `TO app_user` tenant policy on `venue_id = app_current_venue_id()`, `TO app_definer` read policy, grants mirroring `venues` (plus `DELETE` for app_user so delete isolation is testable).
- `app_sys.probe_venue_by_label(p_label text) RETURNS uuid` — `SECURITY DEFINER`, `SET search_path = pg_catalog, public`, owner `app_definer`, `EXECUTE` revoked from `PUBLIC` and granted to `app_user`. It is the template S-02/S-03 copy for device-secret / pairing-code lookups.

#### 3. Cross-venue isolation tests

**File**: `internal/db/isolation_test.go` (new, `package db_test` to avoid an import cycle with `internal/dbtest`)

**Intent**: Prove each isolation guarantee in the Desired End State using `dbtest.New(t, dbtest.WithIsolationFixture())` with two seeded venues A and B (seeded through `WithVenue`, i.e. as `app_user`, to exercise the real path).

**Contract** — one named subtest per guarantee, each asserting both the error/row-count and, where relevant, that B's data is unchanged when re-read from B's context:
- `select_sees_only_own_venue` (venues + isolation_probe)
- `select_other_venue_by_id_returns_no_rows`
- `update_other_venue_affects_zero_rows`
- `delete_other_venue_affects_zero_rows`
- `insert_for_other_venue_rejected` (SQLSTATE `42501`)
- `update_moving_row_to_other_venue_rejected` (WITH CHECK)
- `create_venue_with_foreign_id_rejected` (venues insert where `id` ≠ context)
- `without_venue_sees_nothing_and_cannot_write`
- `malformed_context_fails_closed` (manual `set_config` to `'not-a-uuid'` inside `WithoutVenue` → query errors, SQLSTATE `22P02`)
- `context_does_not_leak_after_commit` and `..._after_rollback` (pool `MaxConns = 1`)
- `zero_venue_id_rejected_before_sql`
- `definer_function_resolves_cross_venue` (from `WithoutVenue`, `app_sys.probe_venue_by_label(B's label)` returns B's id while a direct `SELECT` on `isolation_probe` still returns 0 rows)
- `app_user_cannot_assume_definer` (`SET ROLE app_definer` fails)
- `venue_delete_not_permitted` (`DELETE FROM venues` in own context → permission denied)

#### 4. Catalog drift guard

**File**: `internal/dbtest/catalog.go` (new), `internal/db/catalog_test.go` (new, `package db_test`)

**Intent**: Fail CI when any future migration adds a table or function that weakens isolation, and prove the checker actually detects violations.

**Contract**:
- `dbtest.CatalogViolations(ctx, adminConn) ([]string, error)` returns human-readable violations (empty = clean). Rules:
  1. Every ordinary or partitioned table in schema `public` has `relrowsecurity` **and** `relforcerowsecurity` and ≥ 1 policy — except `var CatalogAllowlist = []string{"goose_db_version"}`. Adding to the allowlist is a deliberate, reviewable act.
  2. No policy on a `public` table applies to `PUBLIC` (`polroles` must not contain `0`).
  3. `app_user` is not superuser, not `BYPASSRLS`, not `CREATEROLE` (`rolcreaterole = false`), owns no relations or functions, and is not a direct or transitive member of `app_definer` or `app_migrator` (checked via `pg_has_role('app_user', ..., 'MEMBER')`).
  4. `app_definer` is `NOLOGIN`, not superuser, not `BYPASSRLS`, not `CREATEROLE`.
  5. Every `prosecdef` function in non-system schemas (`nspname NOT IN ('pg_catalog', 'information_schema')`) lives in schema `app_sys`, is owned by `app_definer`, has `search_path` pinned in `proconfig`, and grants no `EXECUTE` to `PUBLIC` (checked via `has_function_privilege('public', p.oid, 'EXECUTE')` so default `proacl IS NULL` grants are caught).
- `TestCatalog_Clean` — a freshly migrated DB (tested both clean and with `dbtest.WithIsolationFixture()`) yields zero violations.
- `TestCatalog_DetectsViolations` — creates, in its own `dbtest` database, a table without `FORCE`, a table with no policies, a `PUBLIC` policy, a definer function without a pinned `search_path`, and a definer function with `EXECUTE` granted to `PUBLIC`; asserts each produces a violation naming the object.

#### 5. Migration round-trip

**File**: `internal/db/migrate_test.go` (new, `package db_test`)

**Intent**: Keep goose `Down` sections honest from day one (infra risk register: non-reversible migrations).

**Contract**: on a default `dbtest.New(t)` database (production migrations only, no fixture), reset to version 0 via `goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS).DownTo(ctx, 0)` (using `app_migrator` DSN) → re-apply via `db.Migrate` → assert `CatalogViolations` stays empty afterwards.

### Success Criteria:

#### Automated Verification:

- Full suite passes against local Postgres: `make test`
- Suite is stable under parallel packages and repetition: `TEST_DATABASE_URL=postgres://postgres@127.0.0.1:54329/postgres?sslmode=disable go test -race -count=3 ./...` (or `make test TEST_FLAGS='-count=3'` if `Makefile` forwards `TEST_FLAGS`)
- Missing DB fails loudly, not silently: `env -u TEST_DATABASE_URL go test ./internal/db/...` exits non-zero with a message naming `make db-up`
- Short mode needs no DB: `env -u TEST_DATABASE_URL go test -short ./...` passes
- Lint passes: `make lint`

#### Manual Verification:

- Mutation check: temporarily remove `FORCE ROW LEVEL SECURITY` from `00002_venues.sql` → `make test` fails with a catalog violation naming `venues`; revert
- Mutation check: temporarily change the `venues_tenant` policy to `USING (true)` → isolation subtests fail; revert
- Test output names are readable enough that a slice author can see which guarantee broke

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Phase 4: Runtime Skeleton, CI & Docs

### Overview

Wrap the boundary in a runnable binary (`serve` + `migrate`), enforce the suite in CI, and update project docs so future agents use the right commands and role names.

### Changes Required:

#### 1. Server entrypoint

**File**: `cmd/server/main.go`, `cmd/server/config.go` (new)

**Intent**: A minimal real binary F-02 can extend with `/healthz` and logging, and S-01 with routes.

**Contract**:
- Subcommands: no argument / `serve` (default) and `migrate`.
- Config from env: `DATABASE_URL` (required for `serve`), `MIGRATION_DATABASE_URL` (required for `migrate`), `HTTP_ADDR` (default `:8080`). A missing required var exits non-zero with a message naming it.
- `serve`: `db.Open` + `Ping` (fail fast), `http.Server` on an empty `http.ServeMux` with `ReadHeaderTimeout` set and **no** `WriteTimeout`, graceful shutdown on SIGINT/SIGTERM via `signal.NotifyContext` with a bounded shutdown timeout, pool closed after the server stops.
- `migrate`: `db.Migrate(ctx, MIGRATION_DATABASE_URL)` then exit.
- Logging: minimal `log/slog` default; F-02 replaces it with structured output.

#### 2. CI workflow

**File**: `.github/workflows/ci.yml` (new)

**Intent**: Make the isolation suite and catalog guard a merge gate from the very first push.

**Contract**:
- Triggers: `push` to the default branch and `pull_request`.
- Job `test`: `postgres:17` service (`POSTGRES_HOST_AUTH_METHOD=trust`, health-checked, port mapped), `actions/setup-go` with `go-version-file: go.mod`, then `gofmt` check, `go vet ./...`, `go test -race ./...` with `TEST_DATABASE_URL` pointing at the service. The harness bootstraps roles itself, so no init scripts are needed in CI.
- Use current major versions of the official actions. No deploy job (F-02).

#### 3. Project docs

**File**: `CLAUDE.md`, `AGENTS.md`, `context/foundation/architecture.md`

**Intent**: Both `CLAUDE.md` and `AGENTS.md` currently claim `go 1.22.2` / no source code / no build scripts; `architecture.md` §3 names only `app_user` + "migration role" with an older 4-arg `WithVenue` signature and no system path.

**Contract**:
- `CLAUDE.md` "Project state": replace the "no source code" text with the commands (`make db-up`, `make migrate`, `make test`, `make test-short`, `make lint`, `make build`), the `TEST_DATABASE_URL` requirement, and a short "tenant isolation rules" list: tenant SQL only via `db.WithVenue`; every new table needs ENABLE + FORCE RLS with role-scoped policies or a reviewed allowlist entry; cross-venue lookups only through `app_definer`-owned SECURITY DEFINER functions in schema `app_sys` with pinned `search_path`; add a cross-venue test via `dbtest` for every new tenant table.
- `AGENTS.md`: update Go version (`go 1.22.2` → `go 1.27.5`), replace the "Only `@go.mod` and `context/` exist" / "No build scripts" / "No `.git` history" notes with the real `Makefile` commands, `TEST_DATABASE_URL`, three-role + `app_sys` isolation rules, and CI workflow reference so `AGENTS.md` and `CLAUDE.md` stay in sync.
- `architecture.md` §2 & §3: document the three-role model (including `app_definer`'s least-privilege per-table policy model for both read and write system functions such as S-02 pairing and S-04 Undo cleanup), `app_current_venue_id()`, the `app_sys` SECURITY DEFINER system path, and the 3-arg method signature `(*DB).WithVenue(ctx, venueID, fn)` (replacing `db.WithVenue(ctx, pool, venueID, fn)` at §3); fix §2 tree so `migrations/` is the embedded Go package (with `bootstrap/roles.sql`), `internal/db/` no longer claims "SQL migrations", and `internal/dbtest/` exists.

### Success Criteria:

#### Automated Verification:

- Binary builds: `make build` (produces `bin/faro`)
- Binary migrates the dev database: `MIGRATION_DATABASE_URL=postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable bin/faro migrate`
- Server starts and serves the empty mux: start `bin/faro` with `DATABASE_URL` set, then `curl -s -o /dev/null -w '%{http_code}' http://localhost:8080/` prints `404`
- Graceful shutdown: sending SIGTERM to the running `bin/faro` exits 0 within the shutdown timeout
- Missing config fails fast: `env -u DATABASE_URL bin/faro` exits non-zero with a message naming `DATABASE_URL`
- Full suite and lint still pass: `make lint && make test`

#### Manual Verification:

- After pushing to a GitHub remote, the `ci` workflow runs green, including the integration tests against the Postgres service
- Following the `CLAUDE.md` commands from a fresh clone (`make db-up`, `make test`) works without extra steps

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human that the manual testing was successful before proceeding to the next phase.

---

## Testing Strategy

### Unit Tests:

- `VenueID` parsing: nil UUID, empty, malformed, valid round-trip.
- `WithVenue` zero-ID guard returns `ErrNoVenue` before acquiring a connection.

### Integration Tests:

- Cross-venue matrix on `venues` and `isolation_probe` (SELECT / INSERT / UPDATE / DELETE / WITH CHECK moves).
- Fail-closed cases: no context, malformed context, context reset after commit and rollback on a single-connection pool.
- System path: definer function resolves cross-venue; direct reads still blocked; `app_user` cannot `SET ROLE app_definer`.
- Catalog guard: clean on the real schema; detects five deliberately injected violations.
- Migration round-trip: up → down to 0 → up.

### Manual Testing Steps:

1. `make db-up && make test` on a clean checkout — all green.
2. Remove `FORCE ROW LEVEL SECURITY` from `venues` → catalog test fails naming `venues`; revert.
3. Make `venues_tenant` `USING (true)` → isolation subtests fail; revert.
4. Run `bin/faro`, curl `/` (404), Ctrl-C → clean exit.

## Performance Considerations

- Each `WithVenue` call costs one extra round trip (`set_config`) inside the transaction. Negligible locally; on Fly `fra` + an EU Frankfurt database it stays in the low milliseconds (infra doc places app and DB in the same region for this reason).
- `app_current_venue_id()` is `STABLE`, so the planner evaluates it once per statement; policy predicates stay index-friendly on `(venue_id, ...)` leading indexes.
- Fresh database per `dbtest.New` is acceptable at two migrations; revisit with a template-database clone if suite time grows past ~30 s.

## Migration Notes

- Greenfield: no existing data.
- Roles are cluster-level and live outside goose (`migrations/bootstrap/roles.sql`); F-02 runs an equivalent bootstrap on the managed production database before the first `bin/faro migrate`.
- **Managed PostgreSQL risk (F-02 handoff)**: `roles.sql` targets self-managed/superuser Postgres (local Docker and CI). Managed EU Postgres providers (e.g. Neon, Supabase) restrict `SUPERUSER` and may require provider-specific role grants (e.g. granting the admin role membership in `app_migrator` before `CREATE DATABASE ... OWNER app_migrator`, or verifying `app_migrator` can run `CREATE SCHEMA app_sys AUTHORIZATION app_definer` and `ALTER FUNCTION ... OWNER TO app_definer`). F-02 must verify and adapt the production bootstrap script against the chosen provider. Confirmed locally on Postgres 17 (2026-12-22): a non-superuser `CREATEROLE` role cannot run `ALTER ROLE ... NOSUPERUSER`, so `roles.sql` fails there as written. F-02 needs a provider variant and must verify it before other work.
- All migrations carry goose `Down` sections; the round-trip test keeps them working. Production rollback still follows the infra doc's expand/contract rule.

## References

- Roadmap item: `context/foundation/roadmap.md` — F-01
- Architecture: `context/foundation/architecture.md` §2, §3, §5
- Infrastructure risk register (pool tuning, irreversible migrations): `context/foundation/infrastructure.md`
- PRD Access Control & isolation NFR: `context/foundation/prd.md`
- PostgreSQL docs: Row Security Policies (`FORCE`, role-scoped policies), `ALTER TABLE ... FORCE ROW LEVEL SECURITY`
- goose `NewProvider` + `embed.FS`: `github.com/pressly/goose/v3`

## Implementation Notes

Addendum recorded after implementation (2026-12-22). Where it conflicts with the phase text above, the code and this section win.

### Approved deviations

1. **Phase 2 — `migrate` subcommand pulled forward.** `make migrate` (Phase 2 success criteria) runs `go run ./cmd/server migrate`, but `cmd/server` was planned for Phase 4. A minimal `migrate`-only `cmd/server` landed in Phase 2; Phase 4 added `serve`.
2. **Phase 3 — `-short` always skips integration tests.** `dbtest.New` skips under `testing.Short()` even when `TEST_DATABASE_URL` is set (plan: skip only when unset), because the `Makefile` exports a default `TEST_DATABASE_URL` and `make test-short` is documented as unit-only. Without `-short` and without the variable, tests still fail loudly.
3. **Phase 1 — `roles.sql` corrects membership drift.** Besides re-asserting attributes it revokes any `app_user` membership in `app_definer`/`app_migrator`.
4. **Phase 1 — TCP healthcheck.** `pg_isready -h 127.0.0.1` so `docker compose up --wait` does not report healthy while initdb's socket-only server runs.
5. **Phase 4 — bind before logging.** `serve` binds with `net.Listen` before logging, so a busy port fails start-up immediately with a clear error.
6. **Phase 3 — one single-connection pool for all isolation subtests.** `TestIsolation` uses one `dbtest.WithMaxConns(1)` env, so every subtest (not only the leak tests) runs on the same reused physical connection.

### Implementation-review fixes

From `reviews/impl-review.md` (all ten findings fixed):

- Catalog drift guard extended: all non-system schemas (foreign tables rejected), `app_user` policies must reference `app_current_venue_id()` in `USING`/`WITH CHECK` (`dbtest.PolicyAllowlist`), views must be `security_invoker`, materialized views not readable by `app_user`, `app_user` holds no role memberships, definer `search_path` must end with `pg_temp`. `CatalogAllowlist` entries are now schema-qualified.
- Definer template uses `SET search_path = pg_catalog, pg_temp` (supersedes `pg_catalog, public` in Critical Implementation Details).
- `(*db.DB).VerifyRuntimeRole` added; `serve` refuses to start as a superuser, a `BYPASSRLS` role, or a member of `app_definer`/`app_migrator`.
- `WithoutVenue` clears `app.current_venue_id` transaction-locally before `fn`.
- `migrations/00003_inline_current_venue_id.sql` replaces `app_current_venue_id()` with an inlinable SQL-standard body (no `SET` clause).
- Documentation: backfill pattern under FORCE RLS and view/UNIQUE conventions (00002 header), fixture UNIQUE rationale, S-02 must grant `EXECUTE` on `app_current_venue_id()` to `app_definer` (architecture.md §3).

## Progress

> Convention: `- [ ]` pending, `- [x]` done. Append ` — <commit sha>` when a step lands. Do not rename step titles. See `references/progress-format.md`.

### Phase 1: Toolchain, Repository & Local Database

#### Automated

- [x] 1.1 Git repository initialised and `.env` is ignored — eb403e7
- [x] 1.2 Module toolchain is current (`go1.27.5`) — eb403e7
- [x] 1.3 Local database starts healthy (`make db-up`) — eb403e7
- [x] 1.4 Three roles exist with safe attributes — eb403e7
- [x] 1.5 Bootstrap is idempotent — eb403e7
- [x] 1.6 Runtime role can connect to the dev database — eb403e7

#### Manual

- [x] 1.7 Existing Supabase container on 54322 is unaffected — eb403e7

### Phase 2: Tenant Boundary — Schema & `internal/db`

#### Automated

- [x] 2.1 Build and lint pass — 3595418
- [x] 2.2 Unit tests pass without a database — 3595418
- [x] 2.3 Migrations apply cleanly to the dev database — 3595418
- [x] 2.4 Re-running migrations is a no-op — 3595418
- [x] 2.5 `venues` has forced RLS — 3595418

#### Manual

- [x] 2.6 Migration SQL reviewed for role-scoped policies and no venue DELETE grant — 3595418

### Phase 3: Isolation Harness & Catalog Drift Guard

#### Automated

- [x] 3.1 Full suite passes against local Postgres (`make test`) — 4dbbf90
- [x] 3.2 Suite is stable under parallel packages and repetition — 4dbbf90
- [x] 3.3 Missing DB fails loudly, not silently — 4dbbf90
- [x] 3.4 Short mode needs no DB — 4dbbf90
- [x] 3.5 Lint passes — 4dbbf90

#### Manual

- [x] 3.6 Mutation check: removing FORCE on venues fails the catalog test — 4dbbf90
- [x] 3.7 Mutation check: permissive venues policy fails isolation subtests — 4dbbf90
- [x] 3.8 Test output names clearly identify the broken guarantee — 4dbbf90

### Phase 4: Runtime Skeleton, CI & Docs

#### Automated

- [x] 4.1 Binary builds (`make build`) — 192440e
- [x] 4.2 Binary migrates the dev database — 192440e
- [x] 4.3 Server starts and serves the empty mux (404) — 192440e
- [x] 4.4 Graceful shutdown on SIGTERM — 192440e
- [x] 4.5 Missing config fails fast — 192440e
- [x] 4.6 Full suite and lint still pass — 192440e

#### Manual

- [x] 4.7 CI workflow runs green on GitHub — 192440e
- [x] 4.8 CLAUDE.md commands work from a fresh clone — 192440e
