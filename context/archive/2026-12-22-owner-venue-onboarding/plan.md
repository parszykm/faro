# Owner Sign-In and Isolated Venue Onboarding (S-01) Implementation Plan

## Overview

Implement roadmap slice `S-01` (`owner-venue-onboarding`): allow an operator-provisioned restaurant owner to sign in with email and password, create their single isolated venue (`1 venue per owner` in MVP), and land in the Warm Lighthouse Owner Console shell with verified zero visibility into other restaurants across PostgreSQL, HTTP API, and the embedded React/TypeScript web app.

This slice establishes the authentication boundary (`owners`, `owner_sessions`, `app_sys` security-definer functions, operator CLI), the first domain & HTTP API surface (`internal/auth`, `internal/venue`, `internal/httpapi`), and the initial embedded frontend SPA (`web/` via `go:embed`), unlocking `S-02` (lamp pairing) and all downstream slices.

> **Coordination Prerequisite (satisfied 2026-12-29):** `F-02` (`deploy-health-baseline`) is merged to `main` (`9d7b59e`) and this branch is rebased onto it. The Neon go/no-go gate passed (GO, `context/changes/deploy-health-baseline/change.md`). F-02's remaining Progress rows (4.7–4.11: real-tablet SSE checks, probe token removal, runbook check) are manual, touch no code S-01 changes, and do not block S-01 implementation.

## Current State Analysis

- **Tenant boundary ready (`F-01`):** `public.venues` exists (`migrations/00002_venues.sql:25-46`) with `id`, `name` (`CHECK (length(btrim(name)) BETWEEN 1 AND 120)`), and `created_at`, protected by `ENABLE` + `FORCE ROW LEVEL SECURITY` and an inlinable `public.app_current_venue_id()` (`migrations/00003_inline_current_venue_id.sql:12-18`). It does not yet have an `owner_id` column.
- **Database wrapper & drift guard:** `internal/db/db.go:88-163` enforces `WithVenue` / `WithoutVenue` and `VerifyRuntimeRole`. `internal/dbtest/catalog.go:35-53` fails CI if any table in a non-system schema lacks `ENABLE` + `FORCE RLS` or policies, if any `app_user` policy omits `app_current_venue_id()`, or if any `SECURITY DEFINER` function violates `app_sys` / `app_definer` / `search_path` / `PUBLIC` rules.
- **Existing isolation tests depend on `venues`:** `internal/db/isolation_test.go:25-256` inserts directly into `venues (id, name)` via `WithVenue`. Adding `owner_id NOT NULL REFERENCES public.owners(id)` requires updating those test helpers to seed an owner while preserving every F-01 isolation assertion.
- **HTTP baseline from F-02:** `internal/httpapi/router.go:30-48` builds the mux in `NewRouter(Config)` with `GET /healthz`, `GET /readyz`, an `ExtraRoutes func(*http.ServeMux)` seam, and `loggingAndRecovery` (`internal/httpapi/middleware.go:83-148`: request ID, panic recovery, one log line with an allowlist of fields that never includes paths, headers or client IPs). `cmd/server/main.go:68-117` sets up the JSON `slog` logger, version stamping and graceful shutdown, and uses `ExtraRoutes` for the temporary SSE probe (`internal/sseprobe`, removed in S-03). `cmd/server/config.go:40-49` has `loadMigrateConfig()`, which validates `MIGRATION_DATABASE_URL` with `db.ValidateDSN`.
- **Delivery baseline from F-02:** distroless multi-stage `Dockerfile` (copies `cmd/server`, `internal`, `migrations`), `.dockerignore`, `fly.toml` (`shared-cpu-1x`, 256 MB, no `[env]`), and CI (`.github/workflows/ci.yml`): the test job runs `make lint` (`gofmt -l .`, `go vet ./...`, `go vet -tags managed ./...`), `make test`, `make test-managed` and `make image`; the deploy job runs `go run ./cmd/server migrate` against Neon on every push to `main`, then `flyctl deploy`. `docs/runbook.md` lists the `app_migrator` DSN only as a GitHub secret.
- **Managed verification touches `venues`:** `internal/db/managed_test.go:103` (`-tags managed`, run by `make test-managed` in CI and `make verify-managed` against Neon) inserts `public.venues (id, name)` as `app_user` inside a rolled-back transaction. Adding `owner_id NOT NULL` breaks it unless the test can insert without a committed owner.
- **No frontend yet:** `web/` does not exist, `Makefile` and `.github/workflows/ci.yml` only build and test Go (no Node), and `go.mod` (`go 1.27.5`) has `uuid`, `pgx/v5`, and `goose/v3` (no `golang.org/x/crypto` or `golang.org/x/term` yet).

## Desired End State

1. An operator can run `bin/faro owner create --email <email>` and `bin/faro owner reset-password --email <email>` using `MIGRATION_DATABASE_URL` (supporting interactive hidden TTY input, piped stdin, or `--generate` printing a random password once). Resetting a password atomically revokes all active sessions for that owner.
2. An owner visits the web app, signs in at `/login` with email + password, receives an `HttpOnly` + `SameSite=Lax` + `Secure` (default `true`) session cookie backed by a SHA-256 hashed opaque token in `public.owner_sessions` (7-day sliding TTL capped at 30 days, multi-device, single-session logout), and is protected against brute-force login, user enumeration, and cross-origin CSRF.
3. On first sign-in without a venue, `/app` shows the Warm Lighthouse venue onboarding form (`1–120` trimmed characters). Submitting creates exactly one venue for the owner (`POST /api/v1/venue` → `201`; concurrent or repeat attempts return `409 Conflict` and refresh the UI to the existing venue; different owners may share identical venue names with zero cross-tenant leakage).
4. After venue creation, `/app` renders the Owner Console shell (Faro beacon, venue name, Warm Light/Dark theme toggle persisted in `localStorage`, EN/PL language switcher defaulting to EN, Sign out, and a clean ready-for-S-02 state). Unauthenticated `/app` redirects cleanly to `/login`; `/` redirects to `/app`; `/bar` defaults to Warm Dark and shows bar-tablet pairing instructions without leaking any venue metadata.
5. `make lint`, `make test` (including `TestCatalog_Clean`, `TestMigrate_RoundTrip`, DB & HTTP cross-tenant isolation tests for Owner A vs Owner B), frontend `tsc` + Vitest + `vite build`, and `make build` (single binary embedding the built SPA from `internal/webui/dist`) all pass locally and in CI, and the updated multi-stage `Dockerfile` builds the production image with the embedded SPA.

### Key Discoveries:

- `internal/dbtest/catalog.go:138-174`: `appUserPolicyViolations` inspects only policies where `app_user` is in `polroles`. Giving `public.owners` and `public.owner_sessions` `ENABLE` + `FORCE RLS` with policies exclusively for `app_definer` and **zero grants or policies for `app_user`** guarantees `app_user` cannot touch auth tables directly and passes `CatalogViolations` with zero allowlist entries.
- `internal/dbtest/catalog.go:286-337`: `definerFunctionViolations` enforces `app_sys` schema, `app_definer` owner, `pg_temp` last in `search_path`, and no `EXECUTE` for `PUBLIC`. Operator functions (`create_owner`, `reset_owner_password`) can grant `EXECUTE` strictly to `app_migrator` (never `app_user`), keeping account provisioning unreachable from the web runtime.
- `migrations/00002_venues.sql:33-46`: `app_user` already has `SELECT, INSERT, UPDATE` on `public.venues` governed by `venues_tenant` (`id = app_current_venue_id()`), and `app_definer` already has `SELECT` via `venues_definer_read`. Generating `newVenueID := db.NewVenueID()` and executing `INSERT INTO public.venues (id, owner_id, name)` inside `WithVenue(ctx, newVenueID, ...)` keeps all venue reads and writes strictly under `WithVenue` + RLS with zero new `app_definer` write policies on `venues`.
- `context/foundation/infrastructure.md:14,19-28`: Production runs on a 256 MB Fly.io `shared-cpu-1x` Machine with Neon Free during MVP (sleeps after 5 min idle). Argon2id parameters must stay memory-bounded with a concurrency cap, and sliding-session touch writes must be throttled (at most once per hour) so routine reads do not cause write churn.

## What We're NOT Doing

- No public owner sign-up, email verification, self-service password reset, or email provider integration (decided in `roadmap.md` S-01 and `architecture.md` §5).
- No editing an existing venue name (`FR-003` — parked in `roadmap.md`) and no venue deletion (PRD Non-Goal).
- No multi-venue management per owner account (PRD Non-Goal: strictly 1 venue per owner in MVP).
- No lamp tables, lamp pairing UI, bar-tablet pairing tokens/sessions, SSE stream, or lamp simulator (`S-02`–`S-05`).
- No dead/placeholder navigation tabs (`Paired Lamps`, `Bar Tablet Access`, `Lamp Simulator`) in the Owner Console header in `S-01`.
- No duplication of `F-02` deliverables (`/healthz`, `slog` setup, Fly app config, Neon role bootstrap verification).

## Implementation Approach

Follow the F-01 defense-in-depth pattern bottom-up across four incremental, testable phases:

1. **Schema & RLS boundary first:** Lock down `owners`, `owner_sessions`, and `venues.owner_id` in PostgreSQL with zero `app_user` table grants on auth tables, split `app_sys` functions between `app_migrator` (operator) and `app_user` (runtime), and verify against `CatalogViolations`, `TestMigrate_RoundTrip`, and the isolation matrix.
2. **Domain services & operator CLI second:** Implement `internal/auth` (Argon2id + concurrency cap, normalized emails, SHA-256 session lifecycle, bounded-LRU login limiter), `internal/venue` (`WithVenue`-only create/get), and `faro owner create|reset-password` CLI commands with full PostgreSQL integration tests.
3. **HTTP API & security middleware third:** Register `/api/v1/auth/*`, `/api/v1/venue`, cookie + `Origin`/`Sec-Fetch-Site` CSRF enforcement, and `fs.FS`-injected SPA fallback through F-02's `httpapi.Config.ExtraRoutes` seam (inside its logging and recovery middleware), backed by end-to-end HTTP multi-tenant tests.
4. **Embedded SPA & delivery pipeline fourth:** Bootstrap `web/` (Vite + React 19 + TypeScript + Tailwind v4 + React Router + Vitest) with Warm Lighthouse tokens, Dark/Light theme persistence, EN/PL dictionary (EN default), a sentinel `web/go.mod` so Go tooling never walks `web/node_modules`, an `internal/webui/embed.go` bridge with a `.gitkeep` fallback so `go test ./...` stays fast on clean clones, and extend `Makefile`, CI, and F-02's `Dockerfile` for production builds.

## Critical Implementation Details

- **Memory & concurrency constraint (256 MB Fly.io Machine):** Argon2id must use OWASP-compliant `m=19456` (19 MiB), `t=2`, `p=1`, `keyLen=32`, `saltLen=16` guarded by a bounded concurrency semaphore (`cap = 3`, capping peak hash memory at ~57 MiB) with context cancellation while waiting for a slot. Unknown emails must still run a dummy Argon2id verification against a pre-encoded dummy hash so response timing does not enumerate accounts.
- **Sliding-TTL write throttling & opportunistic cleanup:** `app_sys.authenticate_owner_session` extends `expires_at = LEAST(now() + interval '7 days', absolute_expires_at)` and updates `last_seen_at = now()` **only when** `last_seen_at < now() - interval '1 hour'`. Expired sessions for an owner are purged opportunistically inside `app_sys.create_owner_session` (no background polling ticker that would keep Neon Free awake).
- **Cookie & proxy header safety:** Session cookies default to `Secure: true`, `HttpOnly: true`, `SameSite: Lax`, `Path: /`. Only an explicit `COOKIE_SECURE=false` env override (for local HTTP dev / Safari on `localhost`) disables `Secure`. Client IP resolution trusts `Fly-Client-IP` only when `TRUST_FLY_HEADERS=true` (set in Fly config, `false` locally) and otherwise parses `r.RemoteAddr`.
- **F-02 integration seam:** Do not change `httpapi.NewRouter` or `httpapi.Config`. S-01 adds an `OwnerAPI` with `Register(mux *http.ServeMux)`; `cmd/server` composes `ExtraRoutes` as `func(mux) { ownerAPI.Register(mux); if probe != nil { probe.Register(mux) } }`, so every S-01 route runs inside F-02's `loggingAndRecovery`. F-02's `health_test.go` and `middleware_test.go` keep compiling unchanged.
- **ServeMux pattern conflicts panic at start-up:** Go's `ServeMux` panics when two patterns overlap and neither is more specific. `GET /` would conflict with the probe's method-less `/_probe/{token}`, so the SPA catch-all registers as `/` (no method) and enforces `GET`/`HEAD` itself (`405` otherwise); the `/api/` JSON 404 catch-all is also method-less. Method-qualified API routes (`POST /api/v1/auth/login`) and `GET /healthz` stay more specific than both. A test builds the full router with the probe enabled to catch this.
- **No sensitive data in logs:** F-02's request log records only the route pattern, status, duration and size. S-01 handlers must not add log lines containing emails, passwords, cookies, session tokens or client IPs; failed logins are not logged per attempt.
- **Clean-clone `go:embed` invariant:** Vite writes the production bundle to `internal/webui/dist` (outside `web/`). `internal/webui/dist/.gitkeep` is tracked in git while `.gitignore` ignores `internal/webui/dist/*` except `!internal/webui/dist/.gitkeep`. The `web` build script must ensure `.gitkeep` remains present after `vite build` so `git status` stays clean and `//go:embed all:dist` always compiles before `npm run build`.
- **Keep Go tooling out of `web/node_modules`:** `gofmt -l .` and `./...` patterns otherwise walk `web/node_modules`, and some npm packages ship `.go` files (e.g. `flatted/golang`); the go.mod `ignore` directive is rejected by the local toolchain. A sentinel `web/go.mod` (module `github.com/parszykm/faro/web-frontend`, no Go files) makes the go tool skip `web/` as a nested module, and `make lint` formats only `go list -f '{{.Dir}}' ./...` directories.

---

## Phase 1: Database Schema, `app_sys` Auth Functions & Isolation Guardrails

### Overview

Add `public.owners`, `public.owner_sessions`, and the 1:1 `public.venues.owner_id` constraint via goose migration `00004_owners_and_sessions.sql`, expose narrow `app_sys` `SECURITY DEFINER` functions with strict role separation (`app_migrator` vs `app_user`), and extend the F-01 isolation test suite to cover auth tables and operator-only functions.

### Changes Required:

#### 1. Auth & Venue-Ownership Migration

**File**: `migrations/00004_owners_and_sessions.sql`

**Intent**: Create `public.owners` and `public.owner_sessions` with fail-closed `app_definer`-only RLS (zero `app_user` privileges), bind `public.venues` 1:1 to `public.owners`, and define the complete set of `app_sys` `SECURITY DEFINER` functions for operator provisioning and runtime authentication with a full goose `Down` section.

**Contract**:
- `public.owners`:
  - Columns: `id uuid PRIMARY KEY`, `email text NOT NULL UNIQUE CHECK (email = lower(btrim(email)) AND length(email) BETWEEN 3 AND 254 AND position('@' IN email) > 1)`, `password_hash text NOT NULL CHECK (length(password_hash) > 0)`, `created_at timestamptz NOT NULL DEFAULT now()`, `updated_at timestamptz NOT NULL DEFAULT now()`.
  - `ENABLE` + `FORCE ROW LEVEL SECURITY`. Policies `FOR SELECT`, `FOR INSERT`, `FOR UPDATE` strictly `TO app_definer` (`USING (true)` / `WITH CHECK (true)`). `GRANT SELECT, INSERT, UPDATE ON public.owners TO app_definer`. **No grants and no policies for `app_user` or `PUBLIC`.**
- `public.owner_sessions`:
  - Columns: `id uuid PRIMARY KEY`, `owner_id uuid NOT NULL REFERENCES public.owners (id) ON DELETE CASCADE`, `token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32)`, `created_at timestamptz NOT NULL DEFAULT now()`, `expires_at timestamptz NOT NULL`, `absolute_expires_at timestamptz NOT NULL CHECK (absolute_expires_at >= expires_at)`, `last_seen_at timestamptz NOT NULL DEFAULT now()`.
  - Indexes: `(owner_id)` for fast revoke-all, `(expires_at)` for opportunistic cleanup.
  - `ENABLE` + `FORCE ROW LEVEL SECURITY`. Policies `FOR SELECT`, `FOR INSERT`, `FOR UPDATE`, `FOR DELETE` strictly `TO app_definer`. `GRANT SELECT, INSERT, UPDATE, DELETE ON public.owner_sessions TO app_definer`. **No grants and no policies for `app_user` or `PUBLIC`.**
- `public.venues`:
  - `ALTER TABLE public.venues ADD COLUMN owner_id uuid NOT NULL CONSTRAINT venues_owner_id_fkey REFERENCES public.owners (id) DEFERRABLE INITIALLY IMMEDIATE, ADD CONSTRAINT venues_owner_id_key UNIQUE (owner_id);`
  - `DEFERRABLE INITIALLY IMMEDIATE` changes nothing at runtime (the FK is checked per statement unless a transaction runs `SET CONSTRAINTS ... DEFERRED`, and even then at commit). It exists so the managed verification can insert a probe venue as `app_user` with a random `owner_id`, defer the FK, assert RLS, and roll back without creating a committed owner on Neon. `app_user` cannot use it to bypass the FK: a deferred violation still fails the commit.
  - Existing `venues_tenant` (`app_user`) and `venues_definer_read` (`app_definer`) policies remain unchanged (no `app_definer` write policies added on `venues`).
- `app_sys` functions (every function: `SECURITY DEFINER`, `ALTER FUNCTION ... OWNER TO app_definer`, `SET search_path = pg_catalog, pg_temp`, schema-qualified objects, `REVOKE ALL ... FROM PUBLIC`):
  - Operator-only (`GRANT EXECUTE ... TO app_migrator` **only** — never `app_user`):
    - `app_sys.create_owner(p_id uuid, p_email text, p_password_hash text) RETURNS uuid` — inserts normalized email + hash, returns `id`.
    - `app_sys.reset_owner_password(p_email text, p_password_hash text) RETURNS boolean` — updates `password_hash` and `updated_at = now()` for matching normalized email, deletes all rows in `public.owner_sessions` for that owner, returns `true` if the owner existed (`false` otherwise).
  - Runtime (`GRANT EXECUTE ... TO app_user` **only**):
    - `app_sys.lookup_owner_by_email(p_email text) RETURNS TABLE (owner_id uuid, email text, password_hash text, venue_id uuid)` — joins `public.owners` with `LEFT JOIN public.venues` on `owner_id`, returns at most 1 row with minimal auth fields.
    - `app_sys.create_owner_session(p_id uuid, p_owner_id uuid, p_token_hash bytea, p_expires_at timestamptz, p_absolute_expires_at timestamptz) RETURNS void` — opportunistically deletes expired rows in `public.owner_sessions` for `p_owner_id` (`expires_at <= now() OR absolute_expires_at <= now()`) and inserts the new session row.
    - `app_sys.authenticate_owner_session(p_token_hash bytea) RETURNS TABLE (session_id uuid, owner_id uuid, email text, venue_id uuid, expires_at timestamptz, refreshed boolean)` — looks up active session (`expires_at > now() AND absolute_expires_at > now()`), conditionally updates `last_seen_at = now()` and `expires_at = LEAST(now() + interval '7 days', absolute_expires_at)` only if `last_seen_at < now() - interval '1 hour'`, and returns minimal identifiers (`venue_id` via `LEFT JOIN public.venues`), the current `expires_at`, and `refreshed = true` when this call extended the session.
    - `app_sys.revoke_owner_session(p_token_hash bytea) RETURNS void` — deletes the matching session row.
- `-- +goose Down`: drops all 6 `app_sys` functions, drops `venues_owner_id_key` and `owner_id` column from `public.venues`, drops `public.owner_sessions`, drops `public.owners`.

#### 2. Isolation Test Updates & Auth Boundary Coverage

**File**: `internal/db/isolation_test.go`

**Intent**: Keep all F-01 tenant-isolation assertions intact after adding `venues.owner_id`, and prove that `app_user` cannot read or mutate `public.owners` / `public.owner_sessions` directly and cannot invoke operator-only `app_sys` functions.

**Contract**:
- Update `seedVenue` and `venues` insert cases (`create_venue_with_foreign_id_rejected`, `without_venue_sees_nothing_and_cannot_write`) to create distinct test owners via `env.Admin` / `app_migrator` (`app_sys.create_owner`) and pass `owner_id` when inserting into `public.venues`.
- Add subtests under `TestIsolation`:
  - `app_user_cannot_access_auth_tables_directly`: `SELECT`/`INSERT`/`UPDATE`/`DELETE` on `public.owners` and `public.owner_sessions` as `app_user` (both `WithVenue` and `WithoutVenue`) fail with SQLSTATE `42501`.
  - `app_user_cannot_call_operator_functions`: calling `app_sys.create_owner` and `app_sys.reset_owner_password` as `app_user` fails with SQLSTATE `42501`.
  - `venues_enforces_one_venue_per_owner_and_allows_duplicate_names`: inserting a second venue for Owner A fails with SQLSTATE `23505`, while inserting a venue with the exact same `name` for Owner B succeeds.
  - `deferred_owner_fk_still_enforced_at_commit`: as `app_user`, `SET CONSTRAINTS venues_owner_id_fkey DEFERRED`, insert a venue with a random `owner_id`, and commit → fails with SQLSTATE `23503`; no venue row remains.

#### 3. Managed Verification Update

**File**: `internal/db/managed_test.go`

**Intent**: Keep `TestManaged_RLSIsolation` working on Neon and in `make test-managed` after `owner_id` becomes mandatory, without leaving a committed owner in the production database.

**Contract**: Inside the existing rolled-back `WithVenue` transaction, run `SET CONSTRAINTS venues_owner_id_fkey DEFERRED` before inserting the probe venue with a random `owner_id`; the transaction still ends with the intentional rollback, so the deferred FK is never checked and nothing persists. `TestManaged_CatalogClean` needs no change (the new tables must pass it as-is).

### Success Criteria:

#### Automated Verification:

- Migration applies cleanly twice (idempotent): `make migrate && make migrate`
- Catalog drift guard stays clean with zero allowlist additions (`TestCatalog_Clean`) and migration round-trip passes (`TestMigrate_RoundTrip`): `make test TEST_FLAGS='-run "TestCatalog|TestMigrate"'`
- Full isolation suite passes with race detector: `make test`
- Formatting and vetting pass: `make lint`
- Managed-Postgres path (non-superuser admin, bootstrap, migrations twice, managed suite) passes: `make test-managed`

#### Manual Verification:

- Inspect `\d+ public.owners`, `\d+ public.owner_sessions`, `\d+ public.venues`, and `\df+ app_sys.*` via `make db-psql` to confirm roles, constraints, and zero `PUBLIC`/`app_user` grants on auth tables and operator functions

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human before proceeding to Phase 2.

---

## Phase 2: Domain Services (`internal/auth`, `internal/venue`) & Operator CLI

### Overview

Build the Go domain packages for owner authentication, session management, login rate limiting, and tenant-scoped venue creation/retrieval, plus the operator CLI subcommands (`faro owner create` and `faro owner reset-password`) running over `MIGRATION_DATABASE_URL`.

### Changes Required:

#### 1. Go Module Dependencies

**File**: `go.mod`, `go.sum`

**Intent**: Add `golang.org/x/crypto` (Argon2id password hashing) and `golang.org/x/term` (hidden TTY password prompt for operator CLI).

**Contract**: Minimal direct additions only (`golang.org/x/crypto`, `golang.org/x/term`), verified with `make vuln`.

#### 2. Password Hashing, Email Validation & Login Rate Limiter

**File**: `internal/auth/password.go`, `internal/auth/email.go`, `internal/auth/ratelimit.go`

**Intent**: Encapsulate OWASP Argon2id hashing/verification with bounded memory concurrency and constant-time dummy verification, canonical email normalization, and an in-memory bounded-LRU login rate limiter.

**Contract**:
- `password.go`:
  - `HashPassword(ctx context.Context, plain string) (string, error)` and `VerifyPassword(ctx context.Context, plain, encoded string) (bool, error)` using Argon2id (`m=19456`, `t=2`, `p=1`, `saltLen=16`, `keyLen=32`) encoded in standard PHC format (`$argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>`), guarded by a package/instance concurrency semaphore (`cap = 3`) honoring `ctx.Done()`.
  - `VerifyDummy(ctx context.Context, plain string)` runs `VerifyPassword` against a fixed pre-encoded Argon2id hash so invalid-email logins match valid-email timing.
  - Password length policy: minimum 12 characters, maximum 128 bytes (preventing Argon2id input abuse).
- `email.go`:
  - `NormalizeEmail(raw string) (string, error)` trims whitespace, lowercases, validates format (`3..254` chars, single `@` with non-empty local and domain parts, no whitespace/control chars), returns `ErrInvalidEmail` on failure.
- `ratelimit.go`:
  - `LoginLimiter` with bounded LRU capacity (e.g., 4,096 entries) tracking per-IP and per-email token buckets (e.g., IP: burst 10, refill 1/6s; email: burst 5, refill 1/12s) with `Allow(ip, email string) (allowed bool, retryAfter time.Duration)` and injectable clock for deterministic unit tests.

#### 3. Auth & Operator Service

**File**: `internal/auth/service.go`

**Intent**: Implement runtime authentication and session lifecycle (`Login`, `Authenticate`, `Logout`) using `(*db.DB).WithoutVenue` (`app_user`) and operator provisioning (`CreateOwner`, `ResetOwnerPassword`) using a migrator connection (`app_migrator`).

**Contract**:
- Domain types & sentinel errors: `OwnerID` (non-zero UUID wrapper or `uuid.UUID` validated non-nil), `Owner{ID, Email}`, `Session{ID, OwnerID, Email, VenueID *db.VenueID, ExpiresAt, Refreshed bool}`, `ErrInvalidCredentials`, `ErrUnauthenticated`, `ErrOwnerExists`, `ErrOwnerNotFound`, `ErrInvalidEmail`, `ErrWeakPassword`.
- Constants: `SessionSlidingTTL = 7 * 24 * time.Hour`, `SessionMaxTTL = 30 * 24 * time.Hour`, `SessionTokenBytes = 32`.
- Runtime methods on `*auth.Service` (accepts `*db.DB` + injectable `now func() time.Time`):
  - `Login(ctx, email, password) (rawToken string, sess Session, err error)`: normalizes email, calls `app_sys.lookup_owner_by_email` inside `WithoutVenue`; on miss runs `VerifyDummy` and returns `ErrInvalidCredentials`; on password mismatch returns `ErrInvalidCredentials`; on match generates 32 random bytes (`base64.RawURLEncoding`), hashes raw bytes with SHA-256, calls `app_sys.create_owner_session`, returns `(rawToken, sess, nil)`.
  - `Authenticate(ctx, rawToken) (Session, error)`: decodes token (strict length check before hashing), hashes with SHA-256, calls `app_sys.authenticate_owner_session` inside `WithoutVenue`; returns `ErrUnauthenticated` if no active session row is returned; otherwise returns the session with the current `ExpiresAt` and `Refreshed` so the HTTP layer can re-issue the cookie.
  - `Logout(ctx, rawToken) error`: decodes & hashes token, calls `app_sys.revoke_owner_session` inside `WithoutVenue` (idempotent if already absent/malformed).
- Operator functions (accept a `MIGRATION_DATABASE_URL` connection/pool, never the `app_user` runtime pool):
  - `CreateOwner(ctx, conn, email, password) (uuid.UUID, error)`: normalizes email, validates password, hashes with Argon2id, calls `app_sys.create_owner`, maps SQLSTATE `23505` to `ErrOwnerExists`.
  - `ResetOwnerPassword(ctx, conn, email, newPassword) error`: normalizes email, validates password, hashes with Argon2id, calls `app_sys.reset_owner_password`, returns `ErrOwnerNotFound` when `false`.

#### 4. Venue Service

**File**: `internal/venue/service.go`

**Intent**: Implement single-venue creation and retrieval strictly through `(*db.DB).WithVenue`, enforcing trimmed `1–120` rune validation and mapping duplicate owner-venue conflicts cleanly.

**Contract**:
- Types & errors: `Venue{ID db.VenueID, Name string, CreatedAt time.Time}`, `ErrInvalidName`, `ErrAlreadyExists`, `ErrNotFound`.
- `(*Service).Create(ctx context.Context, ownerID uuid.UUID, rawName string) (Venue, error)`:
  - Trims whitespace (`strings.TrimSpace`), validates `1 <= utf8.RuneCountInString(name) <= 120` (rejects empty/whitespace-only/overlong with `ErrInvalidName`).
  - Generates `venueID := db.NewVenueID()`, runs `INSERT INTO public.venues (id, owner_id, name) VALUES ($1, $2, $3) RETURNING id, name, created_at` inside `db.WithVenue(ctx, venueID, ...)`.
  - Maps PostgreSQL `23505` (`venues_owner_id_key`) to `ErrAlreadyExists`.
- `(*Service).Get(ctx context.Context, venueID db.VenueID) (Venue, error)`:
  - Runs `SELECT id, name, created_at FROM public.venues WHERE id = $1` inside `db.WithVenue(ctx, venueID, ...)`.
  - Maps `pgx.ErrNoRows` to `ErrNotFound`.

#### 5. Operator CLI Subcommands

**File**: `cmd/server/main.go`, `cmd/server/owner_cli.go`

**Intent**: Add `faro owner create` and `faro owner reset-password` subcommands to `bin/faro`, using `MIGRATION_DATABASE_URL` so operators manage owner accounts from their trusted environment without exposing provisioning to `app_user`.

**Contract**:
- Dispatch: add an `owner` case to `run()` in `cmd/server/main.go` and extend the usage strings (package doc comment and the `unknown command` error) to `faro [serve|migrate|owner]`.
- CLI usage:
  - `faro owner create --email <email> [--generate]`
  - `faro owner reset-password --email <email> [--generate]`
- Password input behavior:
  - With `--generate`: generates a cryptographically random 24-character password (URL-safe/high-entropy), stores its Argon2id hash, and prints the generated password once to stdout.
  - Without `--generate`: if stdin is a TTY (`term.IsTerminal`), prompts twice (`Password:` / `Confirm password:`) without echo and rejects mismatches; if stdin is piped, reads a single trimmed line from stdin (supporting automated scripts/tests).
  - Never logs or prints user-supplied passwords.
- Connects using `MIGRATION_DATABASE_URL` read through F-02's `loadMigrateConfig()` (so malformed DSNs are rejected without echoing credentials) via a short-lived `pgx.Connect` (closes on exit), never `DATABASE_URL`. Production use: the operator runs the command from their own machine against the Neon direct host with `sslmode=verify-full`, as for `migrate` in `docs/runbook.md`.
- Output: on success prints the normalized email and owner id (plus the generated password once with `--generate`) to stdout; structured logs never include the email or any password.
- Testability: the command logic takes injectable `stdin io.Reader`, `stdout io.Writer`, and an `isTerminal` check so tests can drive the piped and `--generate` paths without a real TTY.

#### 6. Unit & Database Integration Tests

**File**: `internal/auth/password_test.go`, `internal/auth/ratelimit_test.go`, `internal/auth/service_test.go`, `internal/venue/service_test.go`, `cmd/server/owner_cli_test.go`

**Intent**: Verify password hashing, concurrency limits, email normalization, LRU rate limiting, multi-device session lifecycle, sliding TTL throttling & 30-day hard cap, password-reset session revocation, single-venue enforcement under concurrency, and cross-tenant isolation.

**Contract**:
- Unit tests (`-short` safe): Argon2id round-trip + bad password + PHC parse + semaphore cap, email normalization edge cases (`Owner@Bistro.PL`, spaces, invalid), `LoginLimiter` burst/refill/LRU eviction, venue name rune-length boundary (`1`, `120`, `121`, whitespace-only, multibyte UTF-8 like `"Café Żółć"`).
- Integration tests (`dbtest.New(t)`):
  - Owner creation (duplicate email case-insensitively rejected with `ErrOwnerExists`), login (case-insensitive email, wrong password, unknown email all return `ErrInvalidCredentials`).
  - Multi-device login (two sessions active simultaneously); `Logout` on device 1 leaves device 2 valid; `ResetOwnerPassword` revokes **all** sessions immediately and invalidates old password.
  - Sliding TTL: authenticate within 1 hour does not change `expires_at`/`last_seen_at`; after advancing/backdating `last_seen_at` > 1 hour in `env.Admin`, authenticate extends `expires_at` up to `absolute_expires_at` and reports `Refreshed = true` (and `false` on the unthrottled path); past `expires_at` or `absolute_expires_at` returns `ErrUnauthenticated`.
  - Venue isolation: Owner A creates Venue A, Owner B creates Venue B with the **same name** (`"Bistro Roma"`), concurrent goroutines creating a venue for Owner A yield exactly one success and one `ErrAlreadyExists`, `venue.Get(ctx, venueA)` returns only Venue A and cannot read Venue B when called under Venue A's `WithVenue`.
- CLI tests (`cmd/server/owner_cli_test.go`, `dbtest.New(t)` + `env.MigratorDSN`): piped-stdin password creates an owner who can log in; `--generate` prints exactly one password that verifies; missing `MIGRATION_DATABASE_URL`, missing `--email`, duplicate email, weak password, and `reset-password` for an unknown email fail with clear errors and no password echoed.

### Success Criteria:

#### Automated Verification:

- Unit tests pass without database: `make test-short`
- Full suite (unit + PostgreSQL integration + catalog + migration round-trip) passes with `-race`: `make test`
- Formatting, vetting, and vulnerability check pass: `make lint && make vuln`
- Binary builds and the operator CLI creates a fresh owner against the local dev DB (after `make db-up && make migrate`): `make build && ./bin/faro owner create --email "cli-check-$(date +%s)@faro.local" --generate`

#### Manual Verification:

- Run `bin/faro owner create --email demo@faro.local` interactively to verify the hidden password prompt and mismatch handling, then run `bin/faro owner reset-password --email demo@faro.local --generate` and confirm the new password prints once

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human before proceeding to Phase 3.

---

## Phase 3: HTTP API Layer (`internal/httpapi`) & End-to-End API Isolation Tests

### Overview

Build the HTTP API handlers, cookie session middleware, CSRF origin/fetch-metadata guard, login rate limiting, and SPA static/fallback handler in `internal/httpapi`, registered through F-02's `Config.ExtraRoutes` seam so they run inside its request logging and panic recovery.

> **F-02 seam (verified 2026-12-29 after rebase):** `internal/httpapi/router.go` and `internal/httpapi/middleware.go` already exist and stay unchanged. S-01 adds new files only.

### Changes Required:

#### 1. Server Config Extensions

**File**: `cmd/server/config.go`, `cmd/server/main_test.go`, `.env.example`, `fly.toml`

**Intent**: Add explicit, fail-secure runtime configuration for cookie security and Fly proxy headers, validated in `loadServeConfig()` next to F-02's existing checks.

**Contract**:
- `COOKIE_SECURE` (optional boolean, default `true`): sets `Secure` attribute on `faro_owner_session` cookie. Document `COOKIE_SECURE=false` in `.env.example` strictly for local plain-HTTP development.
- `TRUST_FLY_HEADERS` (optional boolean, default `false`): when `true`, client IP for login rate limiting reads `Fly-Client-IP` before falling back to `r.RemoteAddr`. Set `TRUST_FLY_HEADERS = "true"` in a new `[env]` section of `fly.toml` (not a secret).
- `PUBLIC_ORIGIN` (optional URL, e.g. `https://app.faro.example`): when set, the CSRF check requires `Origin` to equal it exactly (scheme + host + port); when unset, the check compares only the `Origin` host with `r.Host`. `X-Forwarded-Host` is never read (behind Fly's TLS termination the internal scheme is `http`, so scheme comparison against `r` would always fail).
- Invalid boolean values or a malformed `PUBLIC_ORIGIN` fail start-up with an error naming the variable; extend `TestLoadConfig_ValidationAndRedaction` in `cmd/server/main_test.go`.

#### 2. HTTP Security Middleware & Helpers

**File**: `internal/httpapi/session.go`, `internal/httpapi/security.go`, `internal/httpapi/json.go` (new files; F-02's `middleware.go` is not modified)

**Intent**: Centralize JSON encoding/decoding (strict size limits & `DisallowUnknownFields`), session cookie extraction/setting, CSRF verification, client IP extraction, and `Cache-Control: no-store` headers.

**Contract**:
- Cookie name: `faro_owner_session` (`HttpOnly: true`, `SameSite: http.SameSiteLaxMode`, `Path: /`, `Secure: cfg.CookieSecure`). `Expires` always mirrors the server-side `sess.ExpiresAt`: set on login, re-issued whenever the session is extended, and cleared with `MaxAge: -1` on logout. Without the re-issue the browser drops the cookie after 7 days and the sliding TTL has no effect.
- `requireOwnerSession`: authenticates cookie via `auth.Service.Authenticate`, stores `auth.Session` in request context, and when `sess.Refreshed` is true writes a fresh `Set-Cookie` (same token, `Expires = sess.ExpiresAt`); returns `401 Unauthorized` (`{"error": "authentication required"}`) + `Cache-Control: no-store` if missing/invalid/expired.
- `requireSameOrigin`: applied to state-changing browser routes (`POST /api/v1/auth/login`, `POST /api/v1/auth/logout`, `POST /api/v1/venue`). Accepts when `Sec-Fetch-Site` is `same-origin` (and if `Origin` is present, it passes the origin rule below), OR when `Sec-Fetch-Site` is absent and `Origin` passes the origin rule. Origin rule: equals `PUBLIC_ORIGIN` exactly when configured, otherwise the `Origin` host (host + port) equals `r.Host`; `X-Forwarded-Host` is ignored. Rejects cross-origin (`Sec-Fetch-Site: cross-site`, `same-site`, or mismatched/missing `Origin`) with `403 Forbidden`. Mutating JSON routes additionally require `Content-Type: application/json` (otherwise `415 Unsupported Media Type`), which cross-site HTML forms cannot send.
- Request body cap: `http.MaxBytesReader` (e.g., 16 KiB) on JSON API routes; unknown fields rejected with `400 Bad Request`.
- Response headers: `Cache-Control: no-store` on all `/api/v1/auth/*` and `/api/v1/venue` responses; basic security headers (`X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`) on all responses.

#### 3. Auth, Venue & SPA Handlers

**File**: `internal/httpapi/owner_api.go`, `internal/httpapi/auth_handlers.go`, `internal/httpapi/venue_handlers.go`, `internal/httpapi/spa.go`

**Intent**: Expose the S-01 REST API contract and serve the embedded SPA (with strict JSON `404` isolation for `/api/*`).

**Contract**:
- `owner_api.go`: `NewOwnerAPI(OwnerAPIConfig) *OwnerAPI` with `OwnerAPIConfig{Auth *auth.Service, Venues *venue.Service, Limiter *auth.LoginLimiter, CookieSecure bool, TrustFlyHeaders bool, PublicOrigin string, SPA fs.FS}` and `(*OwnerAPI).Register(mux *http.ServeMux)`. `NewOwnerAPI` panics on nil `Auth`, `Venues` or `Limiter` (programming error, caught at start-up), while a nil `SPA` is allowed and yields the `503` page.
- Routes (registered by `Register` on the F-02 mux, alongside `GET /healthz` and `GET /readyz`):
  - `POST /api/v1/auth/login`:
    - Checks `LoginLimiter.Allow(clientIP, normalizedEmail)`; if limited → `429 Too Many Requests` with `Retry-After` header.
    - Calls `auth.Service.Login`; on `ErrInvalidCredentials` → `401` (`{"error": "invalid email or password"}`).
    - On success, if the request carried a `faro_owner_session` cookie, revokes that previous session (best effort via `auth.Service.Logout`) so re-login never leaves orphaned session rows.
    - If `sess.VenueID != nil`, fetches venue via `venue.Service.Get(ctx, *sess.VenueID)` (strictly `WithVenue`).
    - Sets session cookie and returns `200 OK` with `{"owner":{"id","email"},"venue":{"id","name","created_at"}|null}`.
  - `POST /api/v1/auth/logout`:
    - Protected by `requireSameOrigin`. Revokes cookie session if present, clears cookie (`MaxAge: -1`), returns `204 No Content`.
  - `GET /api/v1/auth/me`:
    - Protected by `requireOwnerSession`. If `sess.VenueID != nil`, fetches venue via `venue.Service.Get(ctx, *sess.VenueID)`.
    - Returns `200 OK` with `{"owner":{"id","email"},"venue":{"id","name","created_at"}|null}`.
  - `GET /api/v1/venue`:
    - Protected by `requireOwnerSession`. If `sess.VenueID == nil` → `404` (`{"error": "venue not found"}`). Otherwise fetches via `venue.Service.Get(ctx, *sess.VenueID)` → `200 OK` with `{"id","name","created_at"}`. Never reads any client-supplied `venue_id`.
  - `POST /api/v1/venue`:
    - Protected by `requireSameOrigin` + `requireOwnerSession`.
    - If `sess.VenueID != nil` → `409 Conflict` (`{"error": "owner already has a venue"}`).
    - Calls `venue.Service.Create(ctx, sess.OwnerID, body.Name)`: maps `ErrInvalidName` → `400`, `ErrAlreadyExists` → `409`, success → `201 Created` with `{"id","name","created_at"}`.
  - `/api/` catch-all (registered without a method): any unmatched `/api/...` route returns JSON `404 Not Found` (never serves `index.html`).
  - `/` SPA handler (`spa.go`, registered without a method — see Critical Implementation Details on pattern conflicts): accepts injected `fs.FS` and returns `405` for methods other than `GET`/`HEAD`. Serves static assets directly (with immutable cache headers for Vite hashed `/assets/*`, `no-cache` for `index.html`), and falls back to `index.html` for non-API `GET`/`HEAD` paths (`/`, `/login`, `/app`, `/bar`, etc.). If `index.html` is absent from `fs.FS`, returns `503 Service Unavailable` with a clear dev message while keeping `/api/*` and `/healthz` operational.

#### 4. Server Wiring

**File**: `cmd/server/main.go`

**Intent**: Construct `auth.Service`, `auth.LoginLimiter`, `venue.Service`, and `httpapi.NewOwnerAPI(...)`, and register it through `routerCfg.ExtraRoutes` composed with the optional SSE probe.

**Contract**: `ExtraRoutes` becomes `func(mux) { ownerAPI.Register(mux); if probe != nil { probe.Register(mux) } }`; `httpapi.NewRouter` is unchanged. In Phase 3 (before `internal/webui` exists in Phase 4), pass a nil `SPA` (swapped to `webui.DistFS()` in Phase 4) so Phase 3 compiles and passes every API test independently.

#### 5. End-to-End HTTP Multi-Tenant Isolation Tests

**File**: `internal/httpapi/owner_api_test.go`, `internal/httpapi/spa_test.go`, `internal/httpapi/security_test.go`

**Intent**: Prove full HTTP-to-PostgreSQL multi-tenant isolation, authentication security, concurrency handling, and SPA fallback routing using `httptest.NewServer` + `dbtest.New(t)`.

**Contract**:
- Cross-tenant test matrix:
  - Unauthenticated `GET /api/v1/auth/me`, `GET /api/v1/venue`, `POST /api/v1/venue` all return `401`.
  - Owner A logs in → `GET /api/v1/venue` returns `404` → `POST /api/v1/venue` (`"  Bistro Faro  "`) returns `201` with trimmed `"Bistro Faro"` → `GET /api/v1/venue` and `GET /api/v1/auth/me` return Venue A.
  - Owner B logs in → creates Venue B with the **same name** (`"Bistro Faro"`) → `201` with distinct `id`.
  - Owner A's cookie calling `GET /api/v1/venue` and `GET /api/v1/auth/me` sees **only** Venue A (even if query params or JSON payloads try to smuggle Venue B's `id`).
  - Concurrent `POST /api/v1/venue` from Owner C across 5 goroutines returns exactly one `201` and four `409`s, with exactly 1 row in `public.venues` for Owner C.
  - Wrong password and unknown email both return identical `401` body; exceeding login rate limit returns `429` with `Retry-After`.
  - Cross-origin `POST /api/v1/venue` (`Sec-Fetch-Site: cross-site` or foreign `Origin`) returns `403`; a same-host `Origin` as sent through the Vite dev proxy (`Origin: http://localhost:5173`, `Host: localhost:5173`) is accepted; a spoofed `X-Forwarded-Host` matching a foreign `Origin` is still rejected; `POST /api/v1/venue` with `Content-Type: text/plain` or form encoding returns `415`.
  - Sliding cookie: after backdating `last_seen_at` by more than 1 hour via `env.Admin`, `GET /api/v1/auth/me` returns a `Set-Cookie` whose `Expires` matches the extended `expires_at`; an unthrottled request returns no `Set-Cookie`.
  - Re-login with an existing cookie revokes the previous session row (old token returns `401`, new token works).
  - Logout invalidates the current cookie (subsequent `GET /api/v1/auth/me` returns `401`) without invalidating a second device's cookie for the same owner.
  - Password reset via operator function immediately invalidates **all** active cookies for that owner (`401` on next request).
- SPA tests (`spa_test.go`, `-short` safe via `fstest.MapFS`):
  - `GET /`, `GET /login`, `GET /app`, `GET /bar` serve `index.html` with `200`; `/assets/app.js` serves asset with immutable cache header; `GET /api/v1/does-not-exist` returns JSON `404` (never `index.html`); missing `index.html` returns `503`; `POST /login` returns `405`.
  - Router composition: `httpapi.NewRouter` with `ExtraRoutes` registering both the owner API and an `sseprobe` instance builds without a pattern-conflict panic, and `GET /healthz`, `GET /readyz` and a probe path still reach their own handlers.

### Success Criteria:

#### Automated Verification:

- Unit tests pass without database: `make test-short`
- Full Go test suite (including end-to-end HTTP multi-tenant isolation tests) passes with `-race`: `make test`
- Linting and binary build pass: `make lint && make build`

#### Manual Verification:

- Start local dev server (`COOKIE_SECURE=false`), verify `/healthz` still returns `200`, sign in via `curl`, create a venue, confirm second `POST` returns `409`, and verify logout revokes the cookie

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation from the human before proceeding to Phase 4.

---

## Phase 4: Frontend SPA (`web/`), Warm Lighthouse UI & Build/CI/Docker Integration

### Overview

Bootstrap the React + TypeScript + Vite + Tailwind v4 SPA in `web/`, embed its build output (`internal/webui/dist`) into `bin/faro` via `go:embed`, implement the Warm Lighthouse theme system, lightweight EN/PL dictionary, and `S-01` screens (`/login`, `/app` onboarding + Owner Console shell, `/bar` pairing instructions), and integrate frontend checks and builds into `Makefile`, `.github/workflows/ci.yml`, F-02's `Dockerfile`, and repo contributor docs.

### Changes Required:

#### 1. Frontend Project Scaffold & `go:embed` Bridge

**File**: `web/package.json`, `web/tsconfig.json`, `web/vite.config.ts`, `web/index.html`, `web/go.mod`, `internal/webui/embed.go`, `internal/webui/dist/.gitkeep`, `.gitignore`

**Intent**: Initialize the Vite + React 19 + TypeScript + Tailwind CSS v4 + React Router + Vitest workspace with dev API proxying to `:8080` and a clean-clone-safe `go:embed` bridge.

**Contract**:
- Dependencies: `react`, `react-dom`, `react-router-dom`; devDependencies: `vite`, `@vitejs/plugin-react`, `typescript`, `tailwindcss`, `@tailwindcss/vite`, `vitest`, `@testing-library/react`, `@testing-library/user-event`, `@testing-library/jest-dom`, `jsdom`.
- `vite.config.ts`: proxies `/api` and `/healthz` to `http://127.0.0.1:8080` during `vite dev` with `changeOrigin: false` (keeps `Host` equal to the browser `Origin` host so the CSRF origin rule passes); `build.outDir: '../internal/webui/dist'` with `build.emptyOutDir: true` (required explicitly because the directory is outside the Vite root).
- `package.json` scripts: `dev`, `build` (`tsc -b && vite build` followed by a cross-platform node one-liner that recreates `../internal/webui/dist/.gitkeep`), `typecheck` (`tsc --noEmit`), `test` (`vitest run`).
- `web/go.mod`: sentinel nested module (`module github.com/parszykm/faro/web-frontend`, `go 1.27.5`, no Go files) so `./...` and `go list` skip `web/` and `web/node_modules`; a header comment explains why it exists.
- `internal/webui/embed.go` (`package webui`): `//go:embed all:dist` exposing `DistFS() (fs.FS, error)` returning `fs.Sub(distFiles, "dist")`.
- `.gitignore`: ignore `web/node_modules/` and `internal/webui/dist/*`, with `!internal/webui/dist/.gitkeep` unignored.

#### 2. Warm Lighthouse Theme System & Lightweight EN/PL Dictionary

**File**: `web/src/styles/tokens.css`, `web/src/theme/ThemeProvider.tsx`, `web/src/i18n/messages.ts`, `web/src/i18n/I18nProvider.tsx`

**Intent**: Define the exact Warm Lighthouse light and dark color tokens (`design.md` §2), context-aware route defaults with `localStorage` persistence (`design.md` §1), and a lightweight typed EN/PL translation dictionary defaulting to English.

**Contract**:
- `tokens.css`: exact hex/rgba values from `context/foundation/design.md` §2 for `[data-theme="dark"]` and `[data-theme="light"]`, system UI sans-serif + monospace `tabular-nums` font tokens (`design.md` §3), minimum `44px` tap height on interactive form controls.
- `ThemeProvider`: accepts route default (`"light"` on `/login` and `/app`, `"dark"` on `/bar`), respects a manual override stored in `localStorage` (`faro.theme`), sets `document.documentElement.dataset.theme`, and exposes a reusable `ThemeToggle` button in every screen's header.
- `i18n`: typed keys in `messages.ts` with complete `en` and `pl` strings; `I18nProvider` defaults to `"en"`, optionally persists user selection in `localStorage` (`faro.locale`), and exposes `t(key)` plus a compact `EN / PL` toggle. No third-party i18n framework.

#### 3. API Client, Auth Context & `S-01` Pages

**File**: `web/src/api/client.ts`, `web/src/auth/AuthProvider.tsx`, `web/src/App.tsx`, `web/src/pages/LoginPage.tsx`, `web/src/pages/AppPage.tsx`, `web/src/pages/BarPairingPage.tsx`, `web/src/components/BeaconMark.tsx`, `web/src/components/TopBar.tsx`

**Intent**: Implement the full S-01 user journey with deterministic auth routing, accessible error handling, and zero venue-metadata leakage.

**Contract**:
- Routing (`App.tsx`):
  - `/` → `<Navigate to="/app" replace />`
  - `/login` → `LoginPage` (redirects authenticated owners to `/app`)
  - `/app` → protected: shows neutral loading state while `/api/v1/auth/me` resolves; unauthenticated redirects cleanly to `/login` without flashing venue UI; authenticated renders Onboarding card when `venue === null`, or Owner Console shell when `venue !== null`.
  - `/bar` → `BarPairingPage` (defaults to Warm Dark theme; renders bar-tablet pairing instructions & status with theme/language toggle and link to `/login`; never queries or renders any venue metadata).
  - `*` → redirects to `/app` (or clean not-found view without data leakage).
- `LoginPage`: centered Warm Lighthouse card with Faro beacon mark, email + password inputs (`autoComplete="email"` / `"current-password"`, `min-h-[44px]`), inline feedback for `401` (invalid credentials), `429` (too many attempts), and network errors.
- `AppPage` — Onboarding state (`venue === null`): centered card asking for `Venue name` (`1–120` trimmed characters, client + server validation), submit calls `POST /api/v1/venue`. On `201`, updates auth state and transitions immediately to the Owner Console shell; on `409 Conflict`, calls `refresh()` (`/api/v1/auth/me`) and transitions cleanly to the existing venue.
- `AppPage` — Owner Console shell (`venue !== null`): Top header with Faro beacon mark, venue name, Theme toggle, EN/PL switcher, and `Sign out` button (`POST /api/v1/auth/logout` → clears state → navigates to `/login`). Main content displays the active isolated venue summary and a clean ready-for-S-02 state ("Your venue is ready — lamp pairing is coming next"), with zero dead tabs.

#### 4. Wire `webui.DistFS()`, Build Tooling, CI, Dockerfile & Docs

**File**: `cmd/server/main.go`, `Makefile`, `.github/workflows/ci.yml`, `Dockerfile`, `.dockerignore`, `AGENTS.md`, `CLAUDE.md`, `context/foundation/infrastructure.md`, `docs/runbook.md`

**Intent**: Embed the compiled SPA into `bin/faro`, make local dev and production Docker/CI builds seamless, and update contributor and ops docs with the new frontend and operator commands.

**Contract**:
- `cmd/server/main.go`: pass `webui.DistFS()` into `httpapi.OwnerAPIConfig.SPA` (in `httpapi.NewOwnerAPI(...)`).
- `Makefile`: add `web-install`, `web-build`, `web-test`, `web-typecheck`, `web-dev`; make `build` depend on `web-build` (plus add `build-go` for fast Go-only compiles) while keeping `test`, `test-short`, and `test-managed` independent of `web-build`. Change only the `gofmt` line in `lint` to `gofmt -l $$(go list -f '{{.Dir}}' ./...)` while preserving both `go vet ./...` and `go vet -tags managed ./...` from F-02.
- `.github/workflows/ci.yml`: in the `test` job, add Node 24 setup (`actions/setup-node` with `npm` cache for `web/package-lock.json`), run `npm --prefix web ci`, `npm --prefix web run typecheck`, `npm --prefix web run test`, `npm --prefix web run build`, and a guard step failing if `go list ./...` prints any path containing `node_modules`, alongside F-02's existing `make lint`, `make test`, `make test-managed`, and `make image VERSION="${GITHUB_SHA}"` steps.
- `Dockerfile` & `.dockerignore`: add `web/node_modules/` and `internal/webui/dist/*` (with `!internal/webui/dist/.gitkeep`) to `.dockerignore`. In `Dockerfile`, add a `node:24-alpine` stage (`web-build`) running `npm ci && npm run build` so Vite writes `/src/internal/webui/dist`, copy it into the Go `build` stage (`COPY --from=web-build /src/internal/webui/dist ./internal/webui/dist`) after `COPY internal ./internal`, and set `ENV GOMEMLIMIT=180MiB` in the distroless runtime stage so the Go GC keeps the heap well under the 256 MB Fly.io Machine during Argon2id bursts.
- `context/foundation/infrastructure.md` & `docs/runbook.md`: update the Operational Story (Secrets / Migrations) and the runbook credentials/operations sections to document `faro owner create|reset-password` and note that the operator may also use the `app_migrator` DSN from a trusted machine (still never in the Fly app).
- `AGENTS.md` & `CLAUDE.md`: document `web/` structure (including the `web/go.mod` sentinel and `internal/webui` embed bridge), new `Makefile` frontend targets, `faro owner create|reset-password`, and the `COOKIE_SECURE` / `TRUST_FLY_HEADERS` / `PUBLIC_ORIGIN` env vars, plus note that operator-only `app_sys` functions grant `EXECUTE` to `app_migrator` only.

#### 5. Frontend Unit & Component Tests

**File**: `web/src/App.test.tsx`

**Intent**: Guard S-01 UI flows, auth redirects, error states, theme defaults/persistence, and EN/PL switching against regressions.

**Contract**:
- Unauthenticated `/app` redirects to `/login`; `/` redirects to `/app` → `/login`.
- Signing in with `venue: null` renders onboarding form; submitting trimmed venue name calls `POST /api/v1/venue` and transitions to Owner Console showing the venue name.
- `401` and `429` login responses display user-facing inline errors without clearing the email field.
- `409 Conflict` on venue creation triggers `/api/v1/auth/me` refresh and displays the existing venue.
- Clicking `Sign out` calls `POST /api/v1/auth/logout` and returns to `/login`.
- `/bar` defaults to `data-theme="dark"` and displays no venue data; `/login` defaults to `data-theme="light"`; Theme toggle persists in `localStorage`; EN/PL switcher updates visible labels.

### Success Criteria:

#### Automated Verification:

- Frontend type-check, tests, and production bundle pass: `npm --prefix web run typecheck && npm --prefix web run test && npm --prefix web run build`
- Go lint, full test suite (with `-race`), and single-binary build with embedded SPA pass: `make lint && make test && make build`
- `git status` shows no untracked build artifacts under `internal/webui/dist/` (only tracked `.gitkeep`) and `go list ./...` lists no `node_modules` paths
- Docker multi-stage build succeeds cleanly: `make image IMAGE_TAG=faro:s01-check`

#### Manual Verification:

- Provision Owner A and Owner B via CLI, complete sign-in and venue creation (including identical venue name) in two isolated browser sessions against `bin/faro serve`, and confirm strict isolation across reloads
- Verify unauthenticated `/app` redirects to `/login`, `/bar` defaults to Warm Dark with zero venue metadata, Dark/Light toggle persists, EN/PL switcher toggles copy, and desktop + tablet layouts look clean
- Run `bin/faro owner reset-password` for an active owner and confirm immediate redirect to `/login` (`401`) on refresh

---

## Testing Strategy

### Unit Tests:
- `internal/auth`: Argon2id hash/verify + PHC validation + semaphore concurrency cap + dummy timing path; email normalization & rejection edge cases; `LoginLimiter` per-IP & per-email burst/refill and bounded-LRU eviction.
- `internal/venue`: name trimming & UTF-8 rune count (`0`, whitespace-only, `1`, `120`, `121`, multibyte characters).
- `internal/httpapi`: SPA asset serving, `index.html` fallback, JSON `404` on `/api/*`, `503` when `index.html` absent, CSRF `Origin` / `Sec-Fetch-Site` matrix, `Fly-Client-IP` trust toggle.
- `web`: React Router auth redirects, login error states (`401`/`429`), onboarding `201` + `409` recovery, logout, `/bar` dark default & no-leak render, theme persistence, EN/PL switching.

### Integration Tests (PostgreSQL via `internal/dbtest`):
- `internal/db`: `TestCatalog_Clean` (0 violations, 0 allowlist additions), `TestMigrate_RoundTrip`, updated `TestIsolation` + direct `app_user` access denied on `owners`/`owner_sessions` and operator `app_sys` functions.
- `internal/auth`: create owner (case-insensitive duplicate rejected), login, multi-device sessions, single-session logout, password reset revoking all sessions, sliding TTL refresh throttling (> 1 h) and 30-day hard cap expiry.
- `internal/venue`: `WithVenue` create/get, concurrent double-create (`1 success + N ErrAlreadyExists`), identical venue names across two owners.
- `internal/httpapi`: full HTTP cookie flow for Owner A and Owner B against real Postgres verifying zero cross-tenant visibility, client-supplied `venue_id` ignored, `401`/`403`/`409`/`429` status codes, and session revocation.

### Manual Testing Steps:
1. Run `make db-up && make migrate`, provision two owners with `bin/faro owner create`.
2. Start `bin/faro serve` (built via `make build`), verify `/healthz` and embedded SPA on `http://127.0.0.1:8080`.
3. Complete sign-in + venue onboarding in two isolated browser sessions (Owner A and Owner B), verify isolation, reload persistence, theme toggle, EN/PL toggle, and `/bar` unauthenticated view.
4. Reset Owner A's password via CLI and confirm immediate session invalidation on next page load.

## Performance Considerations

- **Argon2id memory cap:** `m=19456` (19 MiB) × max 3 concurrent hashes caps peak password-verification RAM at ~57 MiB. With the default `GOGC=100` the heap target can reach roughly twice the live heap, so the production image sets `GOMEMLIMIT=180MiB` to keep the 256 MB Fly.io Machine safe from OOM under login bursts (and later SSE streams).
- **Neon Free idle friendliness:** Session reads do zero writes when `last_seen_at` is within the last hour; expired sessions are pruned opportunistically during login rather than via a background ticker.
- **In-memory limiter bounds:** `LoginLimiter` enforces a fixed LRU capacity (4,096 keys) so spoofed/random emails or IPs cannot cause unbounded memory growth.

## Migration Notes

- `00004_owners_and_sessions.sql` adds `owner_id NOT NULL UNIQUE CONSTRAINT venues_owner_id_fkey REFERENCES public.owners(id) DEFERRABLE INITIALLY IMMEDIATE` to `public.venues`. Because no user-facing slices exist before `S-01`, `public.venues` has zero rows in dev and production; no backfill is required.
- The migration relies on `app_migrator` creating `SECURITY DEFINER` functions in `app_sys` and running `ALTER FUNCTION ... OWNER TO app_definer` (verified GO on Neon Postgres 17 in `F-02` Phase 1).
- `DEFERRABLE INITIALLY IMMEDIATE` preserves immediate FK enforcement at runtime while letting `TestManaged_RLSIsolation` (`internal/db/managed_test.go`) defer the FK inside its rolled-back probe transaction on Neon without leaving any committed owner row.
- Rollback via `goose Down` cleanly drops all 6 `app_sys` functions, `venues.owner_id`, `owner_sessions`, and `owners` (enforced by `TestMigrate_RoundTrip`).

## References

- Roadmap slice: `context/foundation/roadmap.md` (`S-01`, `F-02`)
- Product requirements: `context/foundation/prd.md` (`US-01`, `FR-001`, `FR-002`, `Access Control`)
- Architecture: `context/foundation/architecture.md` (§2, §3, §5)
- UI/UX spec: `context/foundation/design.md` (§1–§3, §4.1)
- Infrastructure constraints: `context/foundation/infrastructure.md` (256 MB Fly Machine, Neon Free limits, `MIGRATION_DATABASE_URL` off-app)
- F-01 RLS & definer templates: `migrations/00001_rls_foundation.sql`, `migrations/00002_venues.sql`, `internal/dbtest/testdata/fixture.sql`, `internal/dbtest/catalog.go`, `internal/db/isolation_test.go`

## Progress

> Convention: `- [ ]` pending, `- [x]` done. Append ` — <commit sha>` when a step lands. Do not rename step titles. See `references/progress-format.md`.

### Phase 1: Database Schema, `app_sys` Auth Functions & Isolation Guardrails

#### Automated

- [x] 1.1 Migration applies cleanly twice (idempotent): `make migrate && make migrate` — 771a983
- [x] 1.2 Catalog drift guard stays clean with zero allowlist additions (`TestCatalog_Clean`) and migration round-trip passes (`TestMigrate_RoundTrip`): `make test TEST_FLAGS='-run "TestCatalog|TestMigrate"'` — 771a983
- [x] 1.3 Full isolation suite passes with race detector: `make test` — 771a983
- [x] 1.4 Formatting and vetting pass: `make lint` — 771a983
- [x] 1.5 Managed-Postgres path (non-superuser admin, bootstrap, migrations twice, managed suite) passes: `make test-managed` — 771a983

#### Manual

- [x] 1.6 Inspect `\d+ public.owners`, `\d+ public.owner_sessions`, `\d+ public.venues`, and `\df+ app_sys.*` via `make db-psql` to confirm roles, constraints, and zero `PUBLIC`/`app_user` grants on auth tables and operator functions — 771a983

### Phase 2: Domain Services (`internal/auth`, `internal/venue`) & Operator CLI

#### Automated

- [x] 2.1 Unit tests pass without database: `make test-short` — 9327e92
- [x] 2.2 Full suite (unit + PostgreSQL integration + catalog + migration round-trip) passes with `-race`: `make test` — 9327e92
- [x] 2.3 Formatting, vetting, and vulnerability check pass: `make lint && make vuln` — 9327e92
- [x] 2.4 Binary builds and the operator CLI creates a fresh owner against the local dev DB (after `make db-up && make migrate`): `make build && ./bin/faro owner create --email "cli-check-$(date +%s)@faro.local" --generate` — 9327e92

#### Manual

- [x] 2.5 Run `bin/faro owner create --email demo@faro.local` interactively to verify the hidden password prompt and mismatch handling, then run `bin/faro owner reset-password --email demo@faro.local --generate` and confirm the new password prints once — 9327e92

### Phase 3: HTTP API Layer (`internal/httpapi`) & End-to-End API Isolation Tests

#### Automated

- [x] 3.1 Unit tests pass without database: `make test-short` — 60a6531
- [x] 3.2 Full Go test suite (including end-to-end HTTP multi-tenant isolation tests) passes with `-race`: `make test` — 60a6531
- [x] 3.3 Linting and binary build pass: `make lint && make build` — 60a6531

#### Manual

- [x] 3.4 Start local dev server (`COOKIE_SECURE=false`), verify `/healthz` still returns `200`, sign in via `curl`, create a venue, confirm second `POST` returns `409`, and verify logout revokes the cookie — 60a6531

### Phase 4: Frontend SPA (`web/`), Warm Lighthouse UI & Build/CI/Docker Integration

#### Automated

- [x] 4.1 Frontend type-check, tests, and production bundle pass: `npm --prefix web run typecheck && npm --prefix web run test && npm --prefix web run build` — a8d4fc3
- [x] 4.2 Go lint, full test suite (with `-race`), and single-binary build with embedded SPA pass: `make lint && make test && make build` — a8d4fc3
- [x] 4.3 `git status` shows no untracked build artifacts under `internal/webui/dist/` (only tracked `.gitkeep`) and `go list ./...` lists no `node_modules` paths — a8d4fc3
- [x] 4.4 Docker multi-stage build succeeds cleanly: `make image IMAGE_TAG=faro:s01-check` — a8d4fc3

#### Manual

- [x] 4.5 Provision Owner A and Owner B via CLI, complete sign-in and venue creation (including identical venue name) in two isolated browser sessions against `bin/faro serve`, and confirm strict isolation across reloads — a8d4fc3
- [x] 4.6 Verify unauthenticated `/app` redirects to `/login`, `/bar` defaults to Warm Dark with zero venue metadata, Dark/Light toggle persists, EN/PL switcher toggles copy, and desktop + tablet layouts look clean — a8d4fc3
- [x] 4.7 Run `bin/faro owner reset-password` for an active owner and confirm immediate redirect to `/login` (`401`) on refresh — a8d4fc3
