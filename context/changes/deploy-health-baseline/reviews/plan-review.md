<!-- PLAN-REVIEW-REPORT -->
# Plan Review: Deployment and Runtime Health Baseline (F-02)

- **Plan**: `context/changes/deploy-health-baseline/plan.md`
- **Mode**: Deep
- **Date**: 2026-12-23
- **Verdict**: REVISE → SOUND (after fixes)
- **Findings**: 0 critical, 4 warnings, 1 observation

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| End-State Alignment | PASS |
| Lean Execution | PASS |
| Architectural Fitness | PASS |
| Blind Spots | WARNING → PASS |
| Plan Completeness | WARNING → PASS |

## Grounding
Grounding: 12/12 paths ✓, 5/5 symbols ✓, brief↔plan ✓, Progress↔Phase ✓

## Findings

### F1 — Missing DSN password redaction despite Testing Strategy promise

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff (touch surface vs defense-in-depth)
- **Dimension**: Blind Spots
- **Location**: Phase 2 (Server wiring) & Testing Strategy
- **Detail**: Testing Strategy required a unit test for a malformed DSN whose password must not appear in the error, but Phase 2 did not specify DSN validation/redaction in `cmd/server/config.go` or `internal/db/`. `pgx/v5@v5.13.0` (`pgconn/config.go:359-363`) documents that `ParseConfigError` redaction is best-effort only, and `cmd/server/main.go:36` logs the returned error directly.
- **Fix A ⭐ Recommended**: Validate `DATABASE_URL`/`MIGRATION_DATABASE_URL` in `cmd/server/config.go` and discard raw `pgx` DSN parse error details in `internal/db` (`Open`, `Migrate`, `Bootstrap`) so malformed DSNs never leak credentials into logs.
  - Strength: Protects `serve`, `migrate`, `dbsetup`, and future callers of `internal/db`.
  - Tradeoff: Adds two small edits in `internal/db/db.go` and `internal/db/migrate.go`.
  - Confidence: HIGH — verified directly against `pgx/v5@v5.13.0` and `internal/db/`.
  - Blind spot: None significant.
- **Fix B**: Validate and redact DSNs only in `cmd/server/config.go` and `cmd/dbsetup`.
  - Strength: Minimal diff; leaves `internal/db/db.go` and `internal/db/migrate.go` untouched.
  - Tradeoff: Future callers of `db.Open`/`db.Migrate` remain exposed to raw `ParseConfigError`.
  - Confidence: HIGH — covers current F-02 entrypoints.
  - Blind spot: `runMigrate` must share the validation helper with `config.go`.
- **Decision**: FIXED (Fix A)

### F2 — `/readyz` shared ping vulnerable to cache poisoning on early client disconnect

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — concurrency edge case on a public endpoint
- **Dimension**: Blind Spots
- **Location**: Phase 2 — HTTP package and health endpoints
- **Detail**: The plan specified a 5 s cached, shared DB ping on public `GET /readyz` without specifying context ownership or `503` caching policy. If the first caller runs the shared ping on `r.Context()` and disconnects early, it cancels the ping for concurrent callers and caches a false `503` for 5 s while the database is healthy.
- **Fix**: Run the shared ping on a detached server-scoped context (5 s timeout, cancelled only on shutdown) while each caller waits with a `select` on its own `r.Context()`, explicitly cache both `200` and `503` for 5 s, and test early caller disconnect.
  - Strength: Prevents early-disconnect cache poisoning on a public endpoint.
  - Tradeoff: Slightly more handler wiring than passing `r.Context()`.
  - Confidence: HIGH — standard Go coalesced-handler pitfall.
  - Blind spot: `golang.org/x/sync` is currently indirect in `go.mod`; implementation can either promote `singleflight` or use stdlib sync primitives.
- **Decision**: FIXED

### F3 — Forced `502` recovery timer cannot rely on `/healthz` polling, plus `EventSource` `onerror` handling

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — breaks tablet measurement accuracy in Phase 4
- **Dimension**: Blind Spots
- **Location**: Phase 4 — Probe server & Probe page
- **Detail**: During `POST fail?seconds=N`, `/healthz` stays `200`, so polling `/healthz` cannot timestamp when the `502` period ends (and sleep/wake and silent stall have their own anchor events). Additionally, if `EventSource` fires `onerror` while remaining in `CONNECTING`, browser-native retry can bypass client jittered backoff and the 5 s connect timeout.
- **Fix**: Return JSON with the applied duration/end timestamp from `POST fail`, anchor recovery measurement per incident type (deploy: `/healthz` returning `200`; `502`: end of `fail` window; sleep/wake: `visibilitychange`; stall: stall start), and close + recreate `EventSource` via client backoff on any `onerror`.
  - Strength: Makes all five tablet recovery targets accurately measurable and uniform across iPadOS Safari and Android Chrome.
  - Tradeoff: Minor additional JS logic in the probe page (reused by S-03).
  - Confidence: HIGH — directly implied by the `/healthz` contract and `EventSource` behavior.
  - Blind spot: None significant.
- **Decision**: FIXED

### F4 — Unexported `fixture.sql` and missing `package db_test` requirement for `managed_test.go`

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Phase 1 — Managed verification suite
- **Detail**: `isolationFixtureSQL` in `internal/dbtest/dbtest.go:40-41` is unexported, `internal/dbtest/dbtest.go` was missing from Phase 1 item 3, and `internal/db/managed_test.go` must declare `package db_test` to avoid an import cycle with `internal/dbtest`.
- **Fix**: Add `internal/dbtest/dbtest.go` (export `IsolationFixtureSQL() string`) to Phase 1 item 3 and specify `package db_test` for `internal/db/managed_test.go`.
- **Decision**: FIXED

### F5 — Minor blast-radius and reference cleanup

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Key Discoveries, Phase 1, Phase 2
- **Detail**: Stale superuser doc comments in `migrations/migrations.go:7,27` and `internal/dbtest/catalog.go:32`; `Makefile:39` (`make build`) missing `-ldflags` wiring in Phase 2; `internal/db/db.go` not explicitly pinning `MinConns = 0`/`MinIdleConns = 0` after `ParseConfig`; line reference `cmd/server/main.go:31` should be `cmd/server/main.go:28`.
- **Fix**: Add comment updates in Phase 1, `Makefile` `-ldflags` and defensive `MinConns = 0` / `MinIdleConns = 0` pinning in Phase 2, and fix the line citation to `cmd/server/main.go:28`.
- **Decision**: FIXED
