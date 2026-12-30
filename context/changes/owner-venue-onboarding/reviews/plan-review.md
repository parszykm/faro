<!-- PLAN-REVIEW-REPORT -->
# Plan Review: Owner Sign-In and Isolated Venue Onboarding (S-01)

- **Plan**: context/changes/owner-venue-onboarding/plan.md
- **Mode**: Deep
- **Date**: 2026-12-22
- **Verdict**: REVISE → SOUND after triage (all 6 findings fixed)
- **Findings**: 0 critical, 3 warnings, 3 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| End-State Alignment | WARNING |
| Lean Execution | PASS |
| Architectural Fitness | WARNING |
| Blind Spots | WARNING |
| Plan Completeness | WARNING |

## Grounding

10/11 paths ✓ (`Dockerfile` arrives with F-02, acknowledged by the plan), 6/6 symbols ✓ (`WithVenue`, `WithoutVenue`, `VerifyRuntimeRole`, `CatalogViolations`, `seedVenue`, `app_current_venue_id`), brief↔plan ✓, Progress↔Phase structure ✓.

Riskiest claims verified on local Postgres 17:
- `venues.owner_id REFERENCES owners(id)` works for `app_user` with zero privileges on a FORCE-RLS `owners` table (RI check runs as the referenced table's owner) — confirmed by experiment.
- `CatalogViolations` inspects only `app_user` policies, so `app_definer`-only policies on `owners` / `owner_sessions` pass without allowlist entries — confirmed by reading `internal/dbtest/catalog.go`.
- Dev database has 0 rows in `public.venues`, so `ADD COLUMN owner_id ... NOT NULL` applies cleanly.

## Findings

### F1 — Sliding session TTL never reaches the browser

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: End-State Alignment
- **Location**: Phase 3 §2 (cookie contract), Phase 1 §1 (`authenticate_owner_session`)
- **Detail**: The cookie gets `MaxAge` = 7 days only on "login/refresh", and "refresh" is never defined. The server slides `expires_at` up to 30 days, but the browser drops the cookie after 7 days regardless, so the sliding TTL decided in planning (Q2) has no effect. Logging in while holding a valid cookie also leaves the previous session row alive.
- **Fix**: `Authenticate` returns the new `ExpiresAt` plus a `Refreshed` flag; `requireOwnerSession` re-issues `Set-Cookie` with `Expires = ExpiresAt` when the session was extended; `Login` revokes the session behind any presented cookie. Add an HTTP test: backdated `last_seen_at` → response carries a fresh `Set-Cookie`.
- **Decision**: FIXED

### F2 — `web/node_modules` inside the Go module breaks lint and `./...`

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Blind Spots
- **Location**: Phase 4 §1 (`web/embed.go`), §4 (`Makefile`)
- **Detail**: Verified in a scratch module: `gofmt -l .` (used by `make lint`) walks into `web/node_modules`, and `go list ./...` includes Go packages that some npm packages ship (e.g. `flatted/golang`). The go.mod `ignore` directive is rejected by the local toolchain ("unknown directive: ignore").
- **Fix A ⭐ Recommended**: Add a sentinel `web/go.mod` (the go tool skips nested modules, including their `node_modules`), set Vite `build.outDir` to `../internal/webui/dist` (`emptyOutDir: true`), move the bridge to `internal/webui/embed.go`, and lint with `gofmt -l $(go list -f '{{.Dir}}' ./...)`.
  - Strength: Removes the whole class of problem; frontend tooling can never leak into Go patterns.
  - Tradeoff: The embed bridge lives outside `web/`; the `.gitkeep` handling moves to `internal/webui/dist`.
  - Confidence: HIGH — nested-module exclusion is long-standing go tool behaviour.
  - Blind spot: `emptyOutDir` outside the Vite root must be set explicitly or Vite only warns.
- **Fix B**: Keep `web/embed.go`; lint with `gofmt -l $(git ls-files '*.go')`; add a CI step failing if `go list ./...` outputs any `node_modules` path.
  - Strength: Smaller change, layout stays as planned.
  - Tradeoff: `./...` stays fragile against npm dependency changes; CI only detects, does not prevent.
  - Confidence: MED — depends on which npm packages ship Go files.
  - Blind spot: Local `go vet ./...` may still pick up packages before CI flags them.
- **Decision**: FIXED (Fix A)

### F3 — CSRF origin matching is underspecified behind proxies

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Architectural Fitness
- **Location**: Phase 3 §1–§2 (`requireSameOrigin`, `PUBLIC_ORIGIN`)
- **Detail**: "Host / X-Forwarded-Host + scheme": behind Fly's TLS termination the internal scheme is `http` while `Origin` is `https`; `X-Forwarded-Host` should not be trusted; a Vite proxy with `changeOrigin: true` would turn every dev mutation into `403`.
- **Fix**: Compare only the `Origin` host with `r.Host` (or require an exact match with `PUBLIC_ORIGIN` when set); never read `X-Forwarded-Host`; require `Content-Type: application/json` on mutating API routes; Vite proxy `changeOrigin: false`; add a test for a Vite-proxied origin.
- **Decision**: FIXED

### F4 — infrastructure.md says `MIGRATION_DATABASE_URL` lives only in GitHub Actions

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Architectural Fitness
- **Location**: Phase 4 §4 (docs)
- **Detail**: The operator CLI (`faro owner create|reset-password`) needs the migrator DSN on the operator's trusted machine, contradicting the Operational Story in `context/foundation/infrastructure.md`; the plan does not update it.
- **Fix**: In Phase 4 docs step, update infrastructure.md (Secrets / Migrations) to state the operator also holds the migrator DSN locally for `faro owner`, never in the Fly app.
- **Decision**: FIXED

### F5 — Progress titles paraphrase Success Criteria; step 2.4 is not idempotent

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: `## Progress` (2.4, 2.5, 3.4, 4.5–4.7), Phase 2 §5–§6
- **Detail**: Several Progress titles are reworded versions of the phase bullets. Step 2.4 (`owner create --email test@example.com`) fails on its second run and pollutes the dev DB. CLI password input paths (TTY / piped stdin / `--generate`, mismatch) have no automated test.
- **Fix**: Copy titles verbatim; add `cmd/server/owner_cli_test.go` (piped stdin, `--generate`, missing env); use a unique email in 2.4.
- **Decision**: FIXED

### F6 — Argon2id 3×19 MiB on a 256 MB VM with default GOGC

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Blind Spots
- **Location**: Critical Implementation Details (memory), Phase 4 §4 (`Dockerfile`)
- **Detail**: With `GOGC=100` the heap target can reach roughly 2× live memory; login bursts plus future SSE streams leave little headroom on the 256 MB Machine.
- **Fix**: Set `GOMEMLIMIT` (e.g. `180MiB`) in the Dockerfile / fly.toml in Phase 4 and note it in Performance Considerations.
- **Decision**: FIXED
