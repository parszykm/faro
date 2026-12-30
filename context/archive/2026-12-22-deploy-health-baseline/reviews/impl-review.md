<!-- IMPL-REVIEW-REPORT -->
# Implementation Review: Deployment and Runtime Health Baseline (F-02)

- **Plan**: `context/changes/deploy-health-baseline/plan.md`
- **Scope**: Phases 1–3 of 4 (`7697e81`, `df6caae`, `1b08908`); Phase 4 not started
- **Date**: 2026-12-24
- **Verdict**: NEEDS ATTENTION
- **Findings**: 0 critical, 3 warnings, 2 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| Plan Adherence | PASS |
| Scope Discipline | WARNING |
| Safety & Quality | WARNING |
| Architecture | PASS |
| Pattern Consistency | PASS |
| Success Criteria | WARNING (4 items pending, none failed) |

## Success criteria evidence

Run on 2026-12-24 at `1b08908`:

- `make lint`, `make test TEST_FLAGS=-count=1`, `make test-managed`, `make image`: all pass. Image runs as user `65532`, 13.4 MB.
- `fly config validate` passes; one Machine in `fra`, checks 1/1; Fly holds only `DATABASE_URL`.
- Live `/healthz` returns `200` with `df6caae`; `/readyz` returns `200`.
- GitHub `production`: deployment branches limited to `main`, both secrets and `APP_URL` present. The Fly token is app-scoped and expires 2027-03-24.

Pending, not failed: 1.4, 3.4, 3.9, 3.10. The branch has not been pushed, so neither the new CI steps nor the `deploy` job has ever run on GitHub.

Not re-verified: 1.5–1.7 (Neon) and 3.8 (Fly log contents) rest on the notes in `change.md` and `plan.md`.

## Findings

### F1 — Response recorder loses track of headers, and panicked streams end as clean 200s

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: `internal/httpapi/middleware.go:44-64`, `internal/httpapi/middleware.go:81-94`
- **Detail**: Reproduced against a real `httptest` server:
  - A handler that calls `Flush()` before its first write and then panics: `Flush` goes through `Unwrap()` and bypasses the recorder, so recovery writes `Internal Server Error` into the open event stream. The client sees `200`; the log says `500`.
  - A handler that panics after writing: the client gets a complete, error-free `200` response with a truncated body, and the access line is `INFO` with status `200`.
  - `WriteHeader(103)` followed by `WriteHeader(404)`: the `404` is dropped. The client sees `200`; the log says `103`.

  No current route does this, but Phase 4 and S-03 add SSE handlers that will flush through this wrapper.
- **Fix**: Add `FlushError()` to `responseRecorder` that records the implicit `200`, pass 1xx codes through without marking the header as written, and after logging a panic on a started response log the access line at error level and re-raise `http.ErrAbortHandler` so the connection is cut.
  - Strength: Fixes all three cases in one type, before streaming handlers depend on it.
  - Tradeoff: The existing `after_write_preserves_status_and_logs_stack` test must expect the re-raised panic.
  - Confidence: HIGH — each case reproduced; `http.ResponseController` prefers `FlushError` over `Unwrap`.
  - Blind spot: How Fly's proxy presents an aborted response to the browser has not been checked.
- **Decision**: FIXED

### F2 — Role bootstrap reports success while `app_user` keeps a privileged membership

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: `migrations/bootstrap/roles.sql:101-112`
- **Detail**: Postgres tracks memberships per grantor, and `REVOKE` of a grant made by someone else only raises a `WARNING`. Reproduced on Postgres 17: with `app_definer` granted to `app_user` by a superuser, `cmd/dbsetup` run as the managed admin exits 0 and the membership remains. The reverse (granted by the admin, script run by a superuser) behaves the same. The comment above the block promises removal "instead of only warning about it", and the plan wants the script to "fail clearly where it cannot" correct drift. `serve` still refuses such a role through `VerifyRuntimeRole`, so isolation is not silently lost, but setup gives a false all-clear.
- **Fix**: After the revoke loop, re-check `pg_auth_members` and raise an exception naming the role and the remaining membership; add a drift case to `TestManaged_RoleDrift`.
- **Decision**: FIXED

### F3 — flyctl itself is not pinned, only the action that installs it

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: `.github/workflows/ci.yml:78-79`
- **Detail**: The plan pins `superfly/flyctl-actions` to a SHA "because it runs with the deploy token". At that SHA, the action's `version` input defaults to `latest`, so every deploy downloads whatever flyctl is newest and hands that binary `FLY_API_TOKEN`. A flyctl release can also break deploys without any change in this repo.
- **Fix**: Add `with: version: "<x.y.z>"` using the flyctl version already used for the first manual deploy.
- **Decision**: FIXED

### F4 — An interrupted `dbsetup` can leave the admin a member of `app_migrator`

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: `internal/db/bootstrap.go:151-179`
- **Detail**: The plan says the temporary grant is always revoked. If the process or connection dies between `GRANT` and `REVOKE` after the database was created, a re-run returns early because `faro` exists and never revokes. Reproduced by leaving the grant in place and re-running: the membership stays. Risk is small, since the admin holds `ADMIN` on the role and could grant it to itself anyway.
- **Fix**: When the database already exists with the right owner, also run `REVOKE app_migrator FROM CURRENT_USER` (only a warning when there is nothing to revoke).
- **Decision**: FIXED

### F5 — `Config.ExtraRoutes` is an unplanned hook used only by tests

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Scope Discipline
- **Location**: `internal/httpapi/router.go:23-26`
- **Detail**: The plan lists the router's dependencies as a pinger, version, logger, and stopping signal. `ExtraRoutes` was added so tests can mount panicking and streaming handlers; `cmd/server` never sets it. It is harmless, and Phase 4 needs a way to mount the probe routes.
- **Fix**: Keep it and add one line to the plan's Phase 2 contract saying Phase 4 mounts the probe through it.
- **Decision**: FIXED
