# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project state

Faro (`github.com/parszykm/faro`, Go `1.27.5`) is a single-binary Go backend on PostgreSQL 17 with fail-closed Row Level Security. F-01 delivered the tenant-isolation boundary, the runnable binary (`serve`, `migrate`) and CI. F-02 put it live on Fly.io with Neon Postgres; operating procedures are in `docs/runbook.md`. S-01 added owner sign-in, single isolated venue onboarding, the `faro owner` CLI and the embedded React SPA. S-02 added `internal/lamp/`, `faro lamp create`, the lamp list and pairing API with per-owner failed-attempt rate limiting, and the `/pair#CODE` SPA flow. S-03 added the device call endpoint (`internal/device/`, `internal/queue/`), bar-tablet pairing and sessions (`internal/barauth/`), the live `/bar` queue over SSE (`internal/realtime/`), and the standalone lamp simulator (`cmd/lampsim/`). Product and design docs live in `context/foundation/` (`prd.md`, `architecture.md`, `roadmap.md`).

## Commands

Local Postgres runs in Docker on `127.0.0.1:54329` (54322 belongs to an unrelated project). `Makefile` defaults point at it; override any variable through the environment.

- `make db-up` / `make db-down` — start (and wait until healthy) / stop local Postgres. Roles are bootstrapped on first init.
- `make migrate` — apply embedded goose migrations to the dev database as `app_migrator`.
- `make test` — full suite with `-race`: unit tests plus the cross-venue isolation and catalog tests. Needs `make db-up`; integration tests **fail** (never skip) without `TEST_DATABASE_URL`. Extra flags: `make test TEST_FLAGS='-count=1 -v'`.
- `make test-short` — unit tests only, no database.
- `make lint` — `gofmt -l` over Go packages must be empty, then `go vet ./...` and `go vet -tags managed ./...`.
- `make web-install` / `make web-typecheck` / `make web-test` / `make web-build` / `make web-dev` — frontend dependencies, TypeScript check, Vitest tests, bundle to `internal/webui/dist`, and Vite dev proxy (`:5173` → `:8080`).
- `make build` / `make build-go` — build `bin/faro` (embedding `internal/webui/dist`). Run `bin/faro [serve]` with `DATABASE_URL` (optional `COOKIE_SECURE`, `TRUST_FLY_HEADERS`, `PUBLIC_ORIGIN`, `ESCALATION_THRESHOLD_SECONDS`), or `bin/faro migrate` / `bin/faro owner create|reset-password` / `bin/faro lamp create [--count N] [--base-url URL]` with `MIGRATION_DATABASE_URL`.
- `make sim` — run the local lamp simulator (`SIM_ADDR`, default `127.0.0.1:5179`) against `FARO_TARGET` (default `http://127.0.0.1:8080`). It is not part of the runtime image.
- `make test-managed` — managed-Postgres path (`cmd/dbsetup`, migrations, isolation) against a throwaway container with a non-superuser admin.
- `make verify-managed` — the same checks against Neon; needs `MANAGED_ADMIN_URL`, `MANAGED_MIGRATION_URL`, `MANAGED_DATABASE_URL`.
- `make image` — build the runtime container image (`VERSION`, `IMAGE_TAG`).
- `make vuln` — govulncheck.

CI (`.github/workflows/ci.yml`) runs the frontend type-check, tests and build, then `make lint`, `make test`, `make test-managed` and `make image` on every push to `main` and every pull request.

## Frontend

- `web/` is the Vite + React 19 + TypeScript + Tailwind v4 SPA (Node 24). `web/go.mod` is a sentinel nested module that keeps Go tooling out of `web/node_modules`; do not remove it.
- `vite build` writes to `internal/webui/dist`, which `internal/webui` embeds with `go:embed`. Only `dist/.gitkeep` is tracked, so Go code compiles on a clean clone; without a built SPA, UI routes return `503` and `/api/*` keeps working.
- Only owner routes load the session. `/bar` authenticates only with its own bar session and must never use owner endpoints.

## Production rules

- **Every push to `main` migrates Neon and deploys to production**, docs-only changes included.
- Migrations run before the new binary is live and are not rolled back, so each one must work with the previous binary (expand/contract).
- `GET /healthz` returns the running version and never touches the database; Fly checks it. `GET /readyz` pings the database. Never point a frequent check at `/readyz`, and add no periodic background queries: Neon Free must be able to suspend.
- Never log headers, query strings, raw paths or client IPs. Log the route pattern.
- `ResponseWriter` wrappers must implement `Unwrap()`, and long-lived streams must end when `httpapi.Config.Stopping` closes.
- Fly holds only the `app_user` DSN. The `app_migrator` DSN lives in the GitHub `production` environment and (on a trusted operator machine) for `faro owner create|reset-password` and `faro lamp create`, never in Fly; the admin DSN lives in neither.

## Tenant isolation rules

- Tenant SQL only through `(*db.DB).WithVenue(ctx, venueID, fn)`; it sets `app.current_venue_id` transaction-locally. Never session-level `SET`, never a client-supplied venue id, never a zero `db.VenueID`.
- Three roles, none superuser/BYPASSRLS/CREATEROLE: `app_migrator` (runs migrations, owns objects), `app_user` (runtime), `app_definer` (NOLOGIN, owns schema `app_sys`). `app_user` must never be a member of the other two.
- Every new table (any non-system schema) needs `ENABLE` + `FORCE ROW LEVEL SECURITY` and policies scoped to named roles (`TO app_user`, never `PUBLIC`) whose `USING`/`WITH CHECK` reference `app_current_venue_id()`, or a reviewed entry in `dbtest.CatalogAllowlist` / `dbtest.PolicyAllowlist`. Follow the convention in `migrations/00002_venues.sql` (also covers backfills under FORCE RLS).
- Views must be `WITH (security_invoker = true)`; materialized views must never be readable by `app_user` (owner-rights objects bypass RLS, and `app_migrator` can read every venue).
- Cross-venue lookups only through `SECURITY DEFINER` functions in schema `app_sys`, owned by `app_definer`, with `SET search_path = pg_catalog, pg_temp` and every object schema-qualified, `EXECUTE` revoked from `PUBLIC` and granted only to `app_user` (runtime) or only to `app_migrator` (operator provisioning; template: `internal/dbtest/testdata/fixture.sql`).
- `bin/faro serve` refuses to start unless `DATABASE_URL` connects as a role subject to RLS (`(*db.DB).VerifyRuntimeRole`).
- Every new tenant table gets a cross-venue test via `internal/dbtest` (`dbtest.New(t)`); the catalog drift test (`internal/db/catalog_test.go`) fails the build on any rule violation.
- Every migration has a working goose `Down` section (enforced by `TestMigrate_RoundTrip`).

## `context/` layout and conventions

- `context/foundation/` — cross-change living docs (shape-notes, PRD, tech-stack, etc.). **Edit in place**; don't create dated copies. When a doc is fully superseded, move it to `context/foundation/archive/YYYY-MM-DD-<doc>.md` and write the replacement at the original path. Never put change-scoped docs here.
- `context/changes/<change-id>/` — one folder per in-flight change, identified by a `change.md` file (created via `/10x-new`). Holds that change's research, plan, reviews.
- `context/archive/` — completed changes moved here via `/10x-archive`. **Read-only**: never write to it. If a target path resolves under `context/archive/`, abort with: "This change is archived. Open a new change with `/10x-new` instead."
