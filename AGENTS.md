# Repository Guidelines

Faro (`github.com/parszykm/faro`) is a multi-tenant table-call web app using a single-binary Go (`go 1.27.5`) backend, PostgreSQL 17 with fail-closed Row Level Security (RLS), and an embedded React + TypeScript frontend (`web/`, built into `internal/webui/dist`). `F-01` delivered the tenant-isolation boundary, `F-02` put it live on Fly.io with Neon Postgres, `S-01` added owner auth, isolated single-venue onboarding, operator CLI, and the initial Warm Lighthouse SPA, and `S-02` added lamp registration (`faro lamp create`), pairing via unguessable code or `/pair#CODE` link with one-venue enforcement, failed-attempt rate limiting, and the Owner Console lamp list. `S-03` added the device call endpoint (`POST /api/v1/device/call`), revocable bar-tablet access, the live FIFO queue on `/bar` over SSE, the two-tab Owner Console, and the standalone lamp simulator (`make sim`).

## Critical Rules

- Communicate with the user in Polish; write all code, comments, commits, and docs under `context/` in English.
- Never write to `context/archive/` (read-only). If a target path lands under `context/archive/`, stop and open a new change via `/10x-new`.
- Edit `context/foundation/` docs in place; archive superseded versions to `context/foundation/archive/YYYY-MM-DD-<doc>.md` instead of creating dated copies.
- Enforce fail-closed tenant isolation on every venue-scoped query: run it only through `(*db.DB).WithVenue(ctx, venueID, fn)` (transaction-local `set_config('app.current_venue_id', $1, true)`), never session-level `SET`, and never trust client-supplied `venue_id` (`@context/foundation/architecture.md`).
- Keep the three-role model: `app_migrator` (migrations, owns objects), `app_user` (runtime), `app_definer` (NOLOGIN, owns schema `app_sys`); none is superuser/BYPASSRLS/CREATEROLE and `app_user` is never a member of the other two (`@migrations/bootstrap/roles.sql`).
- Every new table (any non-system schema) needs `ENABLE` + `FORCE ROW LEVEL SECURITY` with policies scoped to named roles (never `PUBLIC`) that reference `app_current_venue_id()`, or a reviewed `dbtest.CatalogAllowlist`/`dbtest.PolicyAllowlist` entry; views use `security_invoker = true`, and no materialized view is readable by `app_user`. Follow `@migrations/00002_venues.sql`.
- Cross-venue lookups go only through `SECURITY DEFINER` functions in `app_sys`, owned by `app_definer`, with `SET search_path = pg_catalog, pg_temp`, schema-qualified objects and `EXECUTE` revoked from `PUBLIC` (granted only to `app_user` for runtime functions, or only to `app_migrator` for operator-only provisioning functions; template: `@internal/dbtest/testdata/fixture.sql`).
- Route simulated lamp clicks through the exact external `POST /api/v1/device/call` contract planned for `ESP32-C3-MINI-1` lamps (`cmd/lampsim/`, `make sim`); reject unpaired lamps before queue mutation (`@context/foundation/prd.md`).
- Set `auto_stop_machines = "off"` on Fly.io and send SSE heartbeats every 15–20 s to prevent 60 s idle drops (`@context/foundation/infrastructure.md`).
- Every push to `main` migrates Neon and deploys to production. Migrations are not rolled back, so each must work with the previous binary (expand/contract).
- Never log headers, query strings, raw paths, or client IPs; log the route pattern (`@internal/httpapi/middleware.go`).
- Never point a Fly check or frequent monitor at `/readyz`, and add no periodic background queries: Neon Free must be able to suspend. Fly checks `/healthz`, which never touches the database.

## Commands & Verification

Local Postgres runs via `@docker-compose.yml` on `127.0.0.1:54329`; `@Makefile` defaults point at it (see `@.env.example`). Frontend uses Node 24 in `web/` (with sentinel `web/go.mod` so Go tooling ignores `web/node_modules`).

- `make db-up` / `make db-down` — Start (wait until healthy) / stop local Postgres; roles bootstrap on first init.
- `make migrate` — Apply embedded goose migrations to the dev database as `app_migrator`.
- `make test` — Full suite with `-race` (unit + cross-venue isolation + catalog drift). Requires `TEST_DATABASE_URL` (superuser DSN; defaulted by `Makefile`); integration tests fail, never skip, without it. Extra flags via `TEST_FLAGS`.
- `make test-short` — Unit tests only, no database.
- `make lint` — `gofmt -l` over Go packages must be empty, then `go vet ./...` and `go vet -tags managed ./...`.
- `make web-install` / `make web-typecheck` / `make web-test` / `make web-build` / `make web-dev` — Frontend install, TypeScript check, Vitest tests, bundle to `internal/webui/dist`, and Vite dev server proxying `/api` + `/healthz` to `:8080`.
- `make build` / `make build-go` — Build `bin/faro` (with or without rebuilding `web/`; `serve` needs `DATABASE_URL`, optional `COOKIE_SECURE`, `TRUST_FLY_HEADERS`, `PUBLIC_ORIGIN`, `ESCALATION_THRESHOLD_SECONDS`; `migrate`, `owner create|reset-password`, and `lamp create` need `MIGRATION_DATABASE_URL`).
- `make sim` — Run the local lamp simulator on `SIM_ADDR` (default `127.0.0.1:5179`) against `FARO_TARGET` (default `http://127.0.0.1:8080`).
- `make test-managed` — managed-Postgres path (`cmd/dbsetup`, migrations, isolation) against a throwaway container with a non-superuser admin.
- `make verify-managed` — the same checks against Neon; needs `MANAGED_ADMIN_URL`, `MANAGED_MIGRATION_URL`, `MANAGED_DATABASE_URL`.
- `make image` — build the runtime container image (`VERSION`, `IMAGE_TAG`).
- `make vuln` — Scan reachable Go dependencies with govulncheck.
- CI: `@.github/workflows/ci.yml` runs the frontend type-check, tests and build, `make lint`, `make test`, `make test-managed` and `make image` on pushes to `main` and pull requests, then migrates and deploys from `main`.

## Project Structure & Canonical Docs

- `@go.mod` — Go module manifest (`github.com/parszykm/faro`, Go `1.27.5`; CI reads the version from here).
- `cmd/server/` — `bin/faro` entrypoint (`serve`, `migrate`, `owner create|reset-password`, `lamp create`), env config, graceful shutdown.
- `cmd/dbsetup/` — Managed-Postgres role, password and database setup; not part of the runtime image.
- `cmd/lampsim/` — Standalone local lamp simulator (`make sim`); not part of the runtime image.
- `internal/auth/` — Owner Argon2id password hashing, email normalization, bounded-LRU login & pairing attempt rate limiters, revocable sliding-TTL sessions, and operator account provisioning.
- `internal/venue/` — Tenant-scoped (`WithVenue`) single-venue creation and retrieval.
- `internal/lamp/` — Crockford base32 pairing codes, device secret generation/hashing, tenant-scoped (`WithVenue`) lamp pairing/listing, and transactional operator lamp registration.
- `internal/barauth/` — One-time bar pairing codes and revocable bar-tablet sessions.
- `internal/queue/` — Device authentication, deduplicated call registration, and FIFO queue snapshots.
- `internal/realtime/` — `EventBroker` interface and the in-memory hub that signals venue and session streams.
- `internal/device/` — In-memory rate limits for device calls.
- `internal/httpapi/` — Router, `/healthz`, `/readyz`, request logging, panic recovery, owner auth/venue/lamp API, device call, bar session and SSE stream handlers, CSRF/cookie security, and SPA fallback handler.
- `internal/webui/` — `go:embed` bridge for the built SPA (`internal/webui/dist`).
- `web/` — Vite + React 19 + TypeScript + Tailwind v4 SPA (sentinel `web/go.mod` excludes `web/node_modules` from Go tooling).
- `internal/db/` — `VenueID`, pool, `WithVenue`/`WithoutVenue`, `Migrate`; isolation, catalog and migration tests.
- `internal/dbtest/` — Fresh migrated test database per test (`dbtest.New`), `CatalogViolations` drift guard, test-only fixture.
- `migrations/` — Embedded goose SQL migrations plus `bootstrap/roles.sql` (cluster role bootstrap, outside goose).
- `@docs/runbook.md` — Setup, deploy, rollback, password rotation, logs, and failed-step recovery.
- `@context/foundation/prd.md` — Product scope, `US-01`, `FR-001`–`FR-011`, NFRs, and non-goals.
- `@context/foundation/tech-stack.md` — Starter (`go`), host (`fly`), and CI (`github-actions`) decisions.
- `@context/foundation/architecture.md` — Target layout (`cmd/server/`, `internal/`, `web/`, `migrations/`), RLS pattern, SSE, and `EventBroker`.
- `@context/foundation/infrastructure.md` — Platform choice, operational decisions, and risk register.
- `@context/foundation/design.md` — Warm Lighthouse tokens, FIFO bar layout, and dark/light theme defaults.
- `@context/foundation/roadmap.md` — Active milestone `M-1` (`F-01`–`F-02`, `S-01`–`S-05`) and `/10x-plan` change IDs.
- `context/changes/<change-id>/` — Per-change research, plans, and reviews created via `/10x-new`.

## Testing & Repository Notes

- Every venue-scoped endpoint or query requires a cross-tenant integration test (via `internal/dbtest`) verifying Venue A cannot read, dismiss, or trigger calls in Venue B, and unpaired lamps are rejected; see `@internal/db/isolation_test.go`.
- Test FIFO ordering, repeated-click deduplication, and Undo timestamp restoration against PostgreSQL.
- Every migration needs a working goose `Down` section (`TestMigrate_RoundTrip`).
- Commits follow Conventional Commits: `<type>(<change-id>): <summary> (p<N>)` for plan phases.
