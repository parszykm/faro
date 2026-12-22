<!-- PLAN-REVIEW-REPORT -->
# Plan Review: Multi-tenant Isolation Baseline (F-01)

- **Plan**: `context/changes/tenant-isolation-baseline/plan.md`
- **Mode**: Deep
- **Date**: 2026-12-16
- **Verdict**: REVISE → SOUND (after triage fixes)
- **Findings**: 2 critical, 5 warnings, 1 observation

## Verdicts

| Dimension | Verdict (Initial) | Verdict (Post-Triage) |
|-----------|-------------------|-----------------------|
| End-State Alignment | FAIL | PASS |
| Lean Execution | PASS | PASS |
| Architectural Fitness | WARNING | PASS |
| Blind Spots | FAIL | PASS |
| Plan Completeness | WARNING | PASS |

## Grounding
Grounding: 6/6 paths ✓ (.git & AGENTS.md initially missed), 4/4 env/versions ✓, Progress↔Phase 29/29 ✓, brief↔plan ~ (1 risk gap, resolved)

## Findings

### F1 — `ALTER FUNCTION ... OWNER TO app_definer` fails in PostgreSQL 15–17 (`permission denied for schema public`)

- **Severity**: ❌ CRITICAL
- **Impact**: 🔬 HIGH — architectural stakes; think carefully before deciding
- **Dimension**: Blind Spots
- **Location**: Critical Implementation Details (`plan.md`), Phase 2 §2, Phase 3 §2
- **Detail**: In PostgreSQL 15+, `PUBLIC` lacks `CREATE` on schema `public`. Empirically verified on PG 16.2 and PG 17.6: `ALTER FUNCTION probe_venue_by_label(text) OWNER TO app_definer` executed by `app_migrator` in `public` fails with `ERROR: permission denied for schema public`.
- **Fix A ⭐ Recommended**: Create dedicated schema `app_sys AUTHORIZATION app_definer` with `GRANT USAGE ON SCHEMA app_sys TO app_user` and `ALTER DEFAULT PRIVILEGES FOR ROLE app_definer REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC`, place all SECURITY DEFINER functions in `app_sys`, and update `catalog.go` rule 5 to scan all non-system schemas and enforce `app_sys` placement.
  - Strength: Never grants `CREATE` on `public` to `app_definer`; clean namespace separation; empirically verified on PG 16.2 & 17.6.
  - Tradeoff: Adds one schema (`app_sys`) and schema-qualified calls.
  - Confidence: HIGH — verified empirically on PG 16.2 & 17.6.
  - Blind spot: Managed Postgres (F-02) must permit `CREATE SCHEMA ... AUTHORIZATION app_definer`.
- **Fix B**: Wrap definer creation in temporary `GRANT`/`REVOKE CREATE ON SCHEMA public TO app_definer`.
  - Strength: Keeps everything in `public`.
  - Tradeoff: Fragile on managed Postgres where `app_migrator` may not own `public`.
  - Confidence: HIGH — verified when `app_migrator` owns the DB.
  - Blind spot: Fails if managed Postgres admin owns `public`.
- **Decision**: FIXED (Fix A)

### F2 — Migration round-trip (`migrate_test.go`) fails because `dbtest.New` unconditionally installs `fixture.sql`

- **Severity**: ❌ CRITICAL
- **Impact**: 🔎 MEDIUM — real tradeoff affecting downstream S-01..S-05 tests
- **Dimension**: End-State Alignment
- **Location**: Phase 3 §1, Phase 3 §2, Phase 3 §5
- **Detail**: `dbtest.New` unconditionally applied `testdata/fixture.sql` (`isolation_probe` with FK to `venues` and RLS policy calling `app_current_venue_id()`). Empirically verified on PG 16.2 & 17.6: goose `Down` fails with dependency errors on `DROP TABLE venues` and `DROP FUNCTION app_current_venue_id()`, and all downstream slice tests would inherit fixture objects. `migrate_test.go` also omitted how `DownTo(0)` is invoked.
- **Fix A ⭐ Recommended**: Make fixture opt-in via `dbtest.WithIsolationFixture()` so `dbtest.New(t)` runs production migrations only by default, and specify `goose.NewProvider(...).DownTo(ctx, 0)` in `migrate_test.go`.
  - Strength: Clean `Down` round-trip without `DROP ... CASCADE`; clean production-only DBs for S-01..S-05.
  - Tradeoff: `isolation_test.go` and fixture catalog test explicitly pass `dbtest.WithIsolationFixture()`.
  - Confidence: HIGH — empirically verified.
  - Blind spot: None significant.
- **Fix B**: Keep fixture default and add `dbtest.WithoutFixture()` for `migrate_test.go`.
  - Strength: Smaller change to F-01 test calls.
  - Tradeoff: Downstream slices inherit phantom fixture tables/functions unless opted out.
  - Confidence: HIGH — resolves `migrate_test.go`.
  - Blind spot: Future slices could accidentally depend on fixture objects.
- **Decision**: FIXED (Fix A)

### F3 — Contract break between `db.Open` and `dbtest` `MaxConns` option, plus missing `package db_test`

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Architectural Fitness
- **Location**: Phase 2 §5, Phase 3 §1, §3–§5
- **Detail**: `db.Open(ctx, dsn string)` had no option parameter to cap `MaxConns = 1` for `dbtest`, and `internal/db/{isolation,catalog,migrate}_test.go` importing `internal/dbtest` require `package db_test` to avoid an import cycle.
- **Fix**: Add `opts ...Option` (including `db.WithMaxConns(int32)`) to `db.Open` and specify `package db_test` for the three integration test files.
- **Decision**: FIXED

### F4 — `app_definer` framed as read-only (`FOR SELECT`), but S-02 pairing and S-04 Undo cleanup require writes

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff affecting `architecture.md` role documentation
- **Dimension**: Architectural Fitness
- **Location**: Role model, Critical Implementation Details, Phase 4 §3
- **Detail**: S-02 lamp pairing (`UPDATE lamps SET venue_id = ... WHERE venue_id IS NULL`) and S-04 Undo cleanup (`DELETE FROM active_calls WHERE dismissed_at < ...`) require cross-venue DML via `SECURITY DEFINER`, contradicting a strict "read-only" description of `app_definer`.
- **Fix**: Clarify `app_definer` as owning all approved cross-venue SECURITY DEFINER functions with minimum explicit per-table DML privileges and policies (`SELECT` in F-01; targeted `UPDATE`/`DELETE` added in S-02/S-04).
  - Strength: Preserves the three-role model across S-01..S-05 without role proliferation.
  - Tradeoff: Broadens `app_definer` beyond pure reads, increasing reliance on code review and the catalog guard.
  - Confidence: HIGH — directly grounded in `architecture.md`.
  - Blind spot: None significant.
- **Decision**: FIXED

### F5 — Catalog drift guard gaps (`proacl IS NULL` default PUBLIC execute and role privilege/membership checks)

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Blind Spots
- **Location**: Phase 3 §4
- **Detail**: Default function ACLs have `proacl IS NULL` while `has_function_privilege('public', p.oid, 'EXECUTE')` is `true`; rule 3 also omitted `rolcreaterole = false` and transitive membership via `pg_has_role(..., 'MEMBER')`.
- **Fix**: Mandate `has_function_privilege('public', p.oid, 'EXECUTE')` (with a 5th negative case in `TestCatalog_DetectsViolations`), plus `rolcreaterole = false` and `pg_has_role(..., 'MEMBER')` in rule 3.
- **Decision**: FIXED

### F6 — Phase 4 omits `AGENTS.md` (and `.git/` already exists; `architecture.md` signature drift)

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Current State Analysis, Phase 1 §1, Phase 4 §3, `plan-brief.md`
- **Detail**: `AGENTS.md` exists on disk with stale `go 1.22.2` / pre-code notes and was omitted from Phase 4 §3; `.git/` already exists on `main` (0 commits); `architecture.md:46,68` still shows old `db.WithVenue(ctx, pool, venueID, fn)` and `internal/db/` SQL migrations.
- **Fix**: Add `AGENTS.md` and `architecture.md:46,68` updates to Phase 4 §3, and update Current State Analysis + Phase 1 §1 + `plan-brief.md` to reflect existing `.git/`.
- **Decision**: FIXED

### F7 — Phase 3 Automated Verification step 3.2 fails without `TEST_DATABASE_URL`

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Phase 3 — Automated Verification
- **Detail**: Step 3.2 ran `go test -race -count=3 ./...` without `TEST_DATABASE_URL`, contradicting the fail-loud contract in Phase 3 §1.
- **Fix**: Pass `TEST_DATABASE_URL` explicitly in step 3.2 (or support `make test TEST_FLAGS='-count=3'`).
- **Decision**: FIXED

### F8 — Managed Postgres F-02 role-provisioning risk omitted from `plan.md`

- **Severity**: ℹ️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Blind Spots
- **Location**: Migration Notes vs `plan-brief.md`
- **Detail**: `plan-brief.md` noted the F-02 managed-Postgres role assumption, but `plan.md` omitted it; testing on Supabase PG 17.6 confirmed non-superuser `CREATEROLE` admins may require provider-specific role grants before `CREATE DATABASE ... OWNER` / schema ownership transfer.
- **Fix**: Document the managed-Postgres F-02 bootstrap verification risk in `plan.md` Migration Notes and align `plan-brief.md`.
- **Decision**: FIXED
