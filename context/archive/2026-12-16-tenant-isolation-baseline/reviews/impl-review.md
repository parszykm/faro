<!-- IMPL-REVIEW-REPORT -->
# Implementation Review: Multi-tenant Isolation Baseline (F-01)

- **Plan**: context/changes/tenant-isolation-baseline/plan.md
- **Scope**: Full plan (Phases 1–4 of 4)
- **Date**: 2026-12-22
- **Verdict**: NEEDS ATTENTION
- **Findings**: 0 critical, 6 warnings, 4 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| Plan Adherence | WARNING |
| Scope Discipline | PASS |
| Safety & Quality | WARNING |
| Architecture | WARNING |
| Pattern Consistency | PASS |
| Success Criteria | PASS |

Success criteria evidence: every automated check from Phases 1–4 re-run on 2026-12-22 passed (build, lint, unit, `make test`, `-race -count=3`, missing-DB failure, short mode, migrate x2, forced RLS on `venues`, role attributes, bootstrap idempotency, binary migrate/serve 404/SIGTERM exit 0/missing config). CI runs 51141339526 and 51142743926 on `main` are green. All manual rows were confirmed by the user.

Approved deviations (verified in code): `migrate` subcommand pulled into Phase 2; `dbtest` skips integration tests under `-short` always; `roles.sql` revokes drifted `app_user` memberships; TCP healthcheck; `serve` binds before logging; one `WithMaxConns(1)` env for all isolation subtests.

## Findings

### F1 — Views bypass RLS through the migrator's inherited definer policy, and the drift guard ignores views

- **Severity**: ⚠️ WARNING
- **Impact**: 🔬 HIGH — architectural stakes; think carefully before deciding
- **Dimension**: Safety & Quality
- **Location**: migrations/bootstrap/roles.sql:52-53, internal/dbtest/catalog.go:61-62
- **Detail**: `GRANT app_definer TO app_migrator` (INHERIT by default) makes `venues_definer_read ... TO app_definer USING (true)` apply to `app_migrator` too. A view runs as its owner (`app_migrator`) unless created with `security_invoker`, so a routine migration `CREATE VIEW venue_list AS SELECT * FROM venues; GRANT SELECT ON venue_list TO app_user;` exposes every venue to every tenant. Reproduced on the dev database in a rolled-back transaction: venue A saw 1 row in `venues` but 2 rows through the view. `tableRLSViolations` only inspects `relkind IN ('r','p')`, so CI would stay green.
- **Fix A ⭐ Recommended** (applied): Add a catalog rule that every view in non-system schemas has `security_invoker=true` and that materialized views are not granted to `app_user`; add a matching case to `TestCatalog_DetectsViolations`.
  - Strength: Closes the leak class in CI with a small, local change; keeps the role model and migrations as they are.
  - Tradeoff: The root cause remains — `app_migrator` still reads all tenant rows (matters for data migrations and a misconfigured `DATABASE_URL`, see F6).
  - Confidence: HIGH — the reproduction shows the view path is the realistic leak; `security_invoker` views are evaluated with the caller's RLS.
  - Blind spot: Other owner-rights objects (e.g. rules, triggers calling definer-like code) are not covered.
- **Fix B**: Change the membership to `GRANT app_definer TO app_migrator WITH INHERIT FALSE, SET TRUE` (PG16+) so definer policies no longer cover the migrator; migrations that create/drop `app_sys` objects use `SET LOCAL ROLE app_definer`.
  - Strength: Removes the root cause; the migrator can no longer read across venues at all.
  - Tradeoff: Touches `roles.sql`, `00001` Down (`DROP SCHEMA app_sys`), the fixture and every future definer migration; must be re-verified with `TestMigrate_RoundTrip`.
  - Confidence: MED — relies on RLS role matching honouring INHERIT (it uses privilege inheritance), not yet tested here.
  - Blind spot: Managed-Postgres providers may not support the PG16 membership options (see plan Migration Notes).
- **Decision**: FIXED

### F2 — SECURITY DEFINER template omits pg_temp from search_path; guard accepts any search_path

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/dbtest/testdata/fixture.sql:43, internal/dbtest/catalog.go:188-191
- **Detail**: The fixture (documented as the template S-02/S-03 copy) uses `SET search_path = pg_catalog, public`. When `pg_temp` is not listed, PostgreSQL searches it first for relations, and `app_user` has TEMP on the database via PUBLIC. A copied function with an unqualified table name could be hijacked with a temp table. The guard only checks that some `search_path=` is set.
- **Fix**: Use `SET search_path = pg_catalog, pg_temp` with schema-qualified names in the fixture, make the guard require `pg_temp` last (or an empty search_path), and update the wording in CLAUDE.md/AGENTS.md/plan details.
  - Strength: Follows the PostgreSQL documentation's guidance for SECURITY DEFINER; enforced in CI for every future function.
  - Tradeoff: Future definer functions must schema-qualify every object (`public.lamps`).
  - Confidence: HIGH — documented PostgreSQL behaviour.
  - Blind spot: None significant.
- **Decision**: FIXED

### F3 — Drift guard checks policy existence, not content; only `public`; only two memberships

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/dbtest/catalog.go:61, 81, 139-140
- **Detail**: A policy `TO app_user USING (true)` passes the guard (the test itself creates `bad_not_forced_p` like that). Tables outside `public` (e.g. in `app_sys`, where `app_user` has USAGE) and foreign tables are not inspected. `app_user` membership is only checked against `app_definer`/`app_migrator`, so membership in any other role with a permissive policy would pass. New tenant tables without their own isolation tests rely entirely on this guard.
- **Fix**: Inspect all non-system schemas (incl. foreign tables), require every policy applying to `app_user` to reference `app_current_venue_id()` in `polqual` and `polwithcheck` (with an allowlist), and require `app_user` to hold no role memberships at all; add detection cases.
  - Strength: Turns the guard into a real backstop for slices S-01..S-05.
  - Tradeoff: Text matching on `pg_get_expr` is heuristic; legitimate exceptions need allowlist entries.
  - Confidence: MED — the policy-content rule needs care to avoid false positives.
  - Blind spot: Not yet checked how `pg_get_expr` renders the function call in all policy shapes.
- **Decision**: FIXED

### F4 — architecture.md describes definer functions calling app_current_venue_id(), which app_definer cannot execute

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Architecture
- **Location**: context/foundation/architecture.md:77, migrations/00001_rls_foundation.sql:29-30
- **Detail**: §3 says the S-02 pairing/unpairing `app_sys` functions "take the venue from `app_current_venue_id()`". Those functions run as `app_definer`, but `EXECUTE` on `app_current_venue_id()` is granted only to `app_user`, so the call would fail with permission denied.
- **Fix**: Note in architecture.md §3 that the S-02 migration must `GRANT EXECUTE ON FUNCTION public.app_current_venue_id() TO app_definer`.
- **Decision**: FIXED

### F5 — Approved deviations are not recorded in the plan

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Adherence
- **Location**: context/changes/tenant-isolation-baseline/plan.md
- **Detail**: The six user-approved deviations (listed above) exist only in the conversation. The plan text still says, e.g., "skip only when `TEST_DATABASE_URL` is unset" and "`MaxConns = 1` for the leak test", which no longer matches the code.
- **Fix**: Add an `## Implementation Notes` addendum to plan.md listing the deviations and their reasons.
- **Decision**: FIXED

### F6 — Server does not verify its database role at startup

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: cmd/server/main.go:64-74
- **Detail**: `serve` pings the database but never checks who it connected as. A `DATABASE_URL` pointing at a superuser or `app_migrator` (which reads all venues, see F1) silently disables isolation.
- **Fix**: After `Ping`, query `current_user`'s attributes and refuse to start if it is superuser, has BYPASSRLS, or is a member of `app_definer`/`app_migrator`.
- **Decision**: FIXED

### F7 — WithoutVenue would inherit a stray session-level venue setting

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: internal/db/db.go:109-111
- **Detail**: `WithVenue` overwrites the setting, but `WithoutVenue` runs with whatever the pooled connection carries. Session-level `SET` is forbidden by the rules, so this only matters if that rule is ever broken; the leak tests cover the transaction-local case only.
- **Fix**: Run `SELECT set_config('app.current_venue_id', '', true)` as the first statement in `WithoutVenue`.
- **Decision**: FIXED

### F8 — SET clause prevents inlining of app_current_venue_id()

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: migrations/00001_rls_foundation.sql:19-27
- **Detail**: A SQL function with `SET search_path` is never inlined, and each call saves/restores the GUC. In sequential-scan filters that cost is paid per row on every tenant query; index scans are unaffected because the function is STABLE.
- **Fix**: In a new migration, replace it with a SQL-standard body without the SET clause: `RETURNS uuid STABLE RETURN NULLIF(pg_catalog.current_setting('app.current_venue_id', true), '')::uuid` (resolved at creation, inlinable).
- **Decision**: FIXED

### F9 — Data migrations on tenant tables will silently affect zero rows

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: migrations/00002_venues.sql:1-12
- **Detail**: FORCE RLS applies to the owner `app_migrator`, which has a read path (via the inherited definer policy) but no write policy, so a backfill `UPDATE` in a goose migration reports 0 rows without error.
- **Fix**: Document the pattern in the 00002 header convention: `NO FORCE ROW LEVEL SECURITY` → backfill → `FORCE ROW LEVEL SECURITY` in the same migration (the guard catches a forgotten re-FORCE).
- **Decision**: FIXED

### F10 — Fixture's global UNIQUE contradicts the venue-leading convention

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Architecture
- **Location**: internal/dbtest/testdata/fixture.sql:16
- **Detail**: `label text NOT NULL UNIQUE` is a global unique index not led by `venue_id`; a unique violation (23505) reveals to one tenant that a value exists in another venue. Acceptable for server-generated secrets/codes, risky if copied for user-chosen values.
- **Fix**: Add a comment in the fixture that global uniqueness is only for server-generated, unguessable values; user-chosen values use `UNIQUE (venue_id, ...)`.
- **Decision**: FIXED
