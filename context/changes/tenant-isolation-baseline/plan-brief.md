# Multi-tenant Isolation Baseline (F-01) — Plan Brief

> Full plan: `context/changes/tenant-isolation-baseline/plan.md`

## What & Why

Build the tenant isolation boundary before any user-facing feature exists: three Postgres roles, fail-closed forced Row Level Security, a typed Go `WithVenue` boundary, a narrow SECURITY DEFINER path for lookups that happen before a venue is known, and an automated harness that proves zero cross-venue leakage. Quality is the milestone's main goal and venue isolation is a binding PRD guardrail. Adding fail-closed isolation after features land risks silent cross-venue leaks.

## Starting Point

The repo has only `go.mod` (Go 1.22.2, too old for current pgx/goose), `CLAUDE.md`, `AGENTS.md`, and the `context/` docs (`.git/` exists on `main` with no commits yet). No source or database setup exists. `architecture.md` already settles a shared database with RLS, `app_user`, transaction-local `set_config`, and pgxpool tuning.

## Desired End State

`make db-up && make test` starts local Postgres 17 and runs a green suite proving venue A can never read or change venue B's data. It also proves that missing or malformed venue context fails closed, and that a catalog guard fails the build if a future migration adds a table without forced RLS. `bin/faro migrate` / `bin/faro` run the same embedded migrations and the tenant boundary. CI enforces it all on every PR.

## Key Decisions Made

| Decision | Choice | Why (1 sentence) |
| --- | --- | --- |
| Cross-venue "system" lookups | SECURITY DEFINER functions in schema `app_sys` owned by a `NOLOGIN` `app_definer` role | The bypass surface is a reviewable namespace of SQL functions, `app_definer` never needs `CREATE` on `public`, and `app_user` never gets read-all access |
| FORCE RLS vs definer functions | Role-scoped per-table policies for `app_definer` (`FOR SELECT` in F-01; targeted `UPDATE`/`DELETE` in S-02/S-04) instead of `BYPASSRLS` | FORCE also filters the table owner; this approach works on managed Postgres without superuser and covers write system flows like pairing and Undo cleanup |
| Demo schema | Real minimal `venues` table plus a test-only `isolation_probe` fixture | Proves the child-table pattern without pre-designing slice-owned tables |
| Go-side guard | Typed non-zero `VenueID`; `WithVenue` returns `ErrNoVenue` before any SQL | A missing tenant fails loudly instead of looking like an empty queue or a successful dismiss |
| Drift guard | Catalog test: **every** `public` table must have RLS enabled + forced + role-scoped policies (explicit allowlist) | Stricter than "venue_id tables only": new tables are isolated unless deliberately exempted |
| Go version | Bump to Go 1.27.5 | 1.22 is unsupported; current pgx needs 1.25+, goose needs 1.26+ |
| Migrations | goose, plain SQL embedded via `go:embed`, `bin/faro migrate` | Readable RLS SQL; one binary migrates production |
| Test database | docker-compose Postgres 17 (:54329) + a fresh DB per test; fail (not skip) without DB unless `-short` | Same path locally and in CI; a silent skip can't hide a broken boundary |
| Skeleton | Config + tuned pool + `migrate` + an HTTP server with no routes and graceful shutdown | Real binary for F-02 to extend, without taking over F-02's `/healthz` and logging |

## Scope

**In scope:** `.gitignore` + git baseline, Go bump, compose Postgres, role bootstrap SQL, `venues` + `app_current_venue_id()` + `app_sys` migrations, `internal/db` (`VenueID`, `WithVenue`, `WithoutVenue`, `Migrate`), `internal/dbtest` harness + opt-in fixture, cross-venue matrix tests, catalog guard (+ negative test), migration round-trip, `cmd/server`, GitHub Actions test workflow, `CLAUDE.md` / `AGENTS.md` / `architecture.md` updates.

**Out of scope:** owners/lamps/bar_sessions/active_calls tables, real definer lookups, auth/routes, `/healthz`, structured logging, Dockerfile, Fly deploy, production role provisioning (F-02), venue deletion.

## Architecture / Approach

Defense in depth. **Go layer:** tenant SQL is reachable only through `WithVenue(ctx, VenueID, fn)`, which sets `app.current_venue_id` as the first statement of the transaction. **Database layer:** every table has ENABLE + FORCE RLS; policies are `TO app_user` using `app_current_venue_id()`; NULL or empty context matches nothing, and malformed context raises an error. **System path:** `app_definer`-owned SECURITY DEFINER functions in dedicated schema `app_sys` with pinned `search_path`, EXECUTE granted only to `app_user`. **Drift guard:** a catalog test enforces all of the above for every future migration.

## Phases at a Glance

| Phase | What it delivers | Key risk |
| --- | --- | --- |
| 1. Toolchain & local DB | `.gitignore` baseline, Go 1.27.5, Postgres 17 on :54329, idempotent three-role bootstrap | Toolchain download / port clash with the existing Supabase container |
| 2. Schema & `internal/db` | RLS foundation + `venues` migrations, `VenueID`, `WithVenue`/`WithoutVenue`, `Migrate` | Policies or grants subtly wrong (e.g. implicit PUBLIC) |
| 3. Isolation harness & catalog guard | `dbtest`, fixture + example definer fn, cross-venue matrix, catalog guard, migration round-trip | Role-bootstrap race across parallel test packages |
| 4. Skeleton, CI & docs | `bin/faro` serve/migrate, CI workflow, `CLAUDE.md` + `AGENTS.md` + `architecture.md` updated | CI only verifiable once a GitHub remote exists |

**Prerequisites:** Docker/Colima running; network access to download Go 1.27.5 and modules.
**Estimated effort:** ~3–4 after-hours sessions across 4 phases (Phase 3 is the largest).

## Open Risks & Assumptions

- Assumes the managed production Postgres (F-02) allows creating `NOLOGIN` roles, `CREATE SCHEMA app_sys AUTHORIZATION app_definer`, and `ALTER FUNCTION ... OWNER TO app_definer` by `app_migrator`. Non-superuser managed DB admin roles (e.g. Neon/Supabase) may need provider-specific role grants before `CREATE DATABASE ... OWNER` / `ALTER ROLE`; F-02 must verify and adapt the production bootstrap script.
- Local and CI use loopback trust auth (no passwords); production credentials are F-02's responsibility.
- A fresh database per test is fine at two migrations; it may need a template clone if the suite grows slow.

## Success Criteria (Summary)

- A green `make test` proves no cross-venue read/write, fail-closed missing or malformed context, no context leak on pooled connections, and a working, contained definer path.
- Removing `FORCE` or loosening a policy makes the suite fail, and the failure names the object.
- `bin/faro migrate` and `bin/faro` run against the dev DB, and CI gates every PR on the suite.
