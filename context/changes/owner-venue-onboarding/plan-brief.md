# Owner Sign-In and Isolated Venue Onboarding (S-01) — Plan Brief

> Full plan: `context/changes/owner-venue-onboarding/plan.md`

## What & Why

Deliver Faro's first user-facing vertical slice (`S-01`): an operator-provisioned restaurant owner can sign in with email and password, create their single isolated venue (`1 venue per owner` in MVP), and reach the Warm Lighthouse Owner Console with proven zero cross-tenant visibility. Every downstream slice (lamp pairing, simulated calls, live FIFO bar queue) depends on an authenticated owner bound to an isolated venue.

## Starting Point

`F-01` established the fail-closed PostgreSQL RLS boundary (`public.venues` without `owner_id`, `WithVenue`/`WithoutVenue`, `app_sys` security-definer pattern, `dbtest.CatalogViolations`). `F-02` (`deploy-health-baseline`, merged to `main` at `9d7b59e` and rebased here) delivered `/healthz`, `/readyz`, structured `slog` middleware with an `ExtraRoutes` router seam, `make test-managed`, Neon Postgres 17 GO verification, distroless `Dockerfile`, `fly.toml`, and CI auto-deploy. No auth layer, owner API routes, or `web/` frontend exists yet.

## Desired End State

An operator creates or resets an owner account via `bin/faro owner create|reset-password`. The owner signs in at `/login`, creates their isolated venue at `/app`, and sees the Warm Lighthouse Owner Console (with Dark/Light toggle, EN/PL switch defaulting to EN, and sign-out), while unauthenticated `/app` redirects to `/login` and `/bar` renders Warm Dark bar-pairing instructions with zero venue leakage — all served from one Go binary embedding the built SPA and guarded by DB, HTTP, and UI tests.

## Key Decisions Made

| Decision | Choice | Why (1 sentence) |
| --- | --- | --- |
| Operator provisioning | `faro owner create` & `reset-password` via `MIGRATION_DATABASE_URL` | Keeps account creation and password reset out of the `app_user` web runtime |
| Auth table RLS | `owners` & `owner_sessions` have forced RLS with `app_definer`-only policies (zero `app_user` access) | Passes `CatalogViolations` with zero allowlist entries while enforcing least privilege |
| Session lifecycle | 7-day sliding TTL (30-day max), throttled 1 h refresh with cookie re-issued on extension, multi-device, logout = current, re-login revokes old, reset = all | Smooth UX without write churn on Neon Free and instant lockout on password reset |
| Venue creation | Trimmed `1–120` chars via `WithVenue(newID)`, duplicate names allowed across venues, second venue = `409` | Prevents cross-tenant name leakage (`23505`) while handling concurrent tabs cleanly |
| HTTP security | `SameSite=Lax` + `Sec-Fetch-Site` / `Origin` host (or exact `PUBLIC_ORIGIN`) CSRF guard + JSON-only mutations + bounded-LRU login limiter + OWASP Argon2id (19 MiB, cap 3) + `GOMEMLIMIT` | Protects against CSRF, brute-force, user enumeration, and 256 MB VM OOM kills |
| UI scope & copy | Owner Console shell (ready-for-S-02 state, no dead tabs), `/bar` pairing instructions, EN default + PL dictionary | Matches `design.md` §4.1 cleanly without fake controls, ready for Polish pilot |
| Frontend & `go:embed` | Vite + React 19 + TS + Tailwind v4 + React Router + Vitest; sentinel `web/go.mod`; build to `internal/webui/dist` with `.gitkeep` stub | Go tooling never walks `node_modules`, and `go test ./...` works on clean clones while CI and Docker ship the full SPA |
| F-02 coordination | Rebased onto `F-02` (`9d7b59e`); register routes via `httpapi.Config.ExtraRoutes`, keep `managed_test.go` passing via `DEFERRABLE` FK, and extend `Dockerfile` + CI | Avoids touching F-02's router/middleware while keeping Neon verification and production deploys green |

## Scope

**In scope:** `00004` migration (`owners`, `owner_sessions`, `venues.owner_id UNIQUE`, `app_sys` functions), `internal/auth`, `internal/venue`, `faro owner` CLI, `internal/httpapi` (`/api/v1/auth/*`, `/api/v1/venue`, SPA handler), `web/` SPA (`Warm Lighthouse`, Dark/Light, EN/PL, `/login`, `/app`, `/bar`), DB/HTTP/UI tests, `Makefile`/CI/`Dockerfile` updates.

**Out of scope:** Public sign-up, email provider, venue rename (`FR-003`) or deletion, multi-venue per owner, lamp pairing/management (`S-02`/`S-05`), live bar queue/SSE/simulator (`S-03`/`S-04`), dead placeholder tabs, F-02 deliverables.

## Architecture / Approach

PostgreSQL enforces strict tenant & auth boundaries: `owners` and `owner_sessions` are reachable only through `app_definer`-owned `app_sys` functions (`create_owner`/`reset_owner_password` granted only to `app_migrator`; runtime auth functions granted only to `app_user`), while `public.venues` reads and inserts stay strictly inside `(*db.DB).WithVenue`. Go `net/http` serves the JSON API and embeds the SPA build (`internal/webui/dist`) via `webui.DistFS()`, mounted onto F-02's server and logging baseline.

## Phases at a Glance

| Phase | What it delivers | Key risk |
| --- | --- | --- |
| 1. Schema, `app_sys` & RLS | `00004` migration, split `app_migrator`/`app_user` functions, updated isolation & catalog tests | Breaking F-01 isolation helpers or drifting `CatalogViolations` |
| 2. Domain services & CLI | `internal/auth` (Argon2id, sessions, LRU limiter), `internal/venue`, `faro owner` CLI + DB tests | Argon2id memory spikes or subtle sliding-TTL / concurrency bugs |
| 3. HTTP API & E2E tests | `/api/v1/auth/*`, `/api/v1/venue`, cookie/CSRF middleware, SPA handler, HTTP multi-tenant tests | Integration seam drift with parallel `F-02` router/logging |
| 4. Frontend SPA & build | `web/` (Vite/React/TS/Tailwind/Vitest), Warm Lighthouse + EN/PL, `go:embed`, CI & `Dockerfile` | `go:embed` breaking clean `go test` or Docker multi-stage build issues |

**Prerequisites:** Satisfied — `F-02` merged (`9d7b59e`, Neon three-role gate GO) and branch rebased; Docker + Go 1.27.5 + Node 24 available locally.
**Estimated effort:** ~3–4 after-hours sessions across 4 phases.

## Open Risks & Assumptions

- `F-02`'s remaining unchecked Progress items (4.7–4.11: real-tablet SSE verification, probe token unset, runbook check) are manual operational checks; `S-01` avoids `ServeMux` conflicts with `internal/sseprobe` by using method-less `/` and `/api/` catch-alls.
- In-memory login rate limiter resets on Fly Machine restart (acceptable for single-instance MVP).
- The operator keeps the `app_migrator` DSN on a trusted machine for `faro owner`; `infrastructure.md` and `docs/runbook.md` are updated in Phase 4 to reflect this.

> Plan review (2026-12-22): 6 findings, all fixed — see `context/changes/owner-venue-onboarding/reviews/plan-review.md`. Rebased onto `F-02` (`9d7b59e`) and seam-aligned on 2026-12-29.

## Success Criteria (Summary)

- Operator provisions/resets owners via CLI, and password reset immediately logs out all active browser sessions.
- Owner A and Owner B can sign in and each create one isolated venue (even with identical names), with automated DB and HTTP tests proving zero cross-tenant leakage.
- Single `bin/faro` binary (and multi-stage Docker image) serves the Warm Lighthouse SPA (`/login`, `/app`, `/bar`) with green Go + frontend tests and zero `CatalogViolations`.
