# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project state

Faro (`github.com/parszykm/faro`, Go `1.27.5`) is a single-binary Go backend on PostgreSQL 17 with fail-closed Row Level Security. F-01 delivered the tenant-isolation boundary, the runnable binary (`serve`, `migrate`) and CI. Product and design docs live in `context/foundation/` (`prd.md`, `architecture.md`, `roadmap.md`).

## Commands

Local Postgres runs in Docker on `127.0.0.1:54329` (54322 belongs to an unrelated project). `Makefile` defaults point at it; override any variable through the environment.

- `make db-up` / `make db-down` — start (and wait until healthy) / stop local Postgres. Roles are bootstrapped on first init.
- `make migrate` — apply embedded goose migrations to the dev database as `app_migrator`.
- `make test` — full suite with `-race`: unit tests plus the cross-venue isolation and catalog tests. Needs `make db-up`; integration tests **fail** (never skip) without `TEST_DATABASE_URL`. Extra flags: `make test TEST_FLAGS='-count=1 -v'`.
- `make test-short` — unit tests only, no database.
- `make lint` — `gofmt -l` must be empty, then `go vet ./...`.
- `make build` — build `bin/faro`. Run it with `DATABASE_URL` set (`bin/faro` or `bin/faro serve`; `HTTP_ADDR` defaults to `:8080`), or `bin/faro migrate` with `MIGRATION_DATABASE_URL`.
- `make vuln` — govulncheck.

CI (`.github/workflows/ci.yml`) runs `make lint` and `make test` against a `postgres:17` service on every push to `main` and every pull request.

## Tenant isolation rules

- Tenant SQL only through `(*db.DB).WithVenue(ctx, venueID, fn)`; it sets `app.current_venue_id` transaction-locally. Never session-level `SET`, never a client-supplied venue id, never a zero `db.VenueID`.
- Three roles, none superuser/BYPASSRLS/CREATEROLE: `app_migrator` (runs migrations, owns objects), `app_user` (runtime), `app_definer` (NOLOGIN, owns schema `app_sys`). `app_user` must never be a member of the other two.
- Every new table (any non-system schema) needs `ENABLE` + `FORCE ROW LEVEL SECURITY` and policies scoped to named roles (`TO app_user`, never `PUBLIC`) whose `USING`/`WITH CHECK` reference `app_current_venue_id()`, or a reviewed entry in `dbtest.CatalogAllowlist` / `dbtest.PolicyAllowlist`. Follow the convention in `migrations/00002_venues.sql` (also covers backfills under FORCE RLS).
- Views must be `WITH (security_invoker = true)`; materialized views must never be readable by `app_user` (owner-rights objects bypass RLS, and `app_migrator` can read every venue).
- Cross-venue lookups only through `SECURITY DEFINER` functions in schema `app_sys`, owned by `app_definer`, with `SET search_path = pg_catalog, pg_temp` and every object schema-qualified, `EXECUTE` revoked from `PUBLIC` and granted to `app_user` (template: `internal/dbtest/testdata/fixture.sql`).
- `bin/faro serve` refuses to start unless `DATABASE_URL` connects as a role subject to RLS (`(*db.DB).VerifyRuntimeRole`).
- Every new tenant table gets a cross-venue test via `internal/dbtest` (`dbtest.New(t)`); the catalog drift test (`internal/db/catalog_test.go`) fails the build on any rule violation.
- Every migration has a working goose `Down` section (enforced by `TestMigrate_RoundTrip`).

## `context/` layout and conventions

- `context/foundation/` — cross-change living docs (shape-notes, PRD, tech-stack, etc.). **Edit in place**; don't create dated copies. When a doc is fully superseded, move it to `context/foundation/archive/YYYY-MM-DD-<doc>.md` and write the replacement at the original path. Never put change-scoped docs here.
- `context/changes/<change-id>/` — one folder per in-flight change, identified by a `change.md` file (created via `/10x-new`). Holds that change's research, plan, reviews.
- `context/archive/` — completed changes moved here via `/10x-archive`. **Read-only**: never write to it. If a target path resolves under `context/archive/`, abort with: "This change is archived. Open a new change with `/10x-new` instead."
