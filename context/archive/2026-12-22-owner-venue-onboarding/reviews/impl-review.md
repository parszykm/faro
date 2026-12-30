<!-- IMPL-REVIEW-REPORT -->
# Implementation Review: Owner Sign-In and Isolated Venue Onboarding (S-01)

- **Plan**: context/changes/owner-venue-onboarding/plan.md
- **Scope**: Phases 1-4 of 4 (`origin/main...cd44bb2`)
- **Date**: 2026-12-30
- **Verdict**: NEEDS ATTENTION
- **Findings**: 0 critical, 7 warnings, 3 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| Plan Adherence | WARNING |
| Scope Discipline | PASS |
| Safety & Quality | WARNING |
| Architecture | PASS |
| Pattern Consistency | PASS |
| Success Criteria | FAIL (`make vuln` tooling only, see F8) |

## Success criteria evidence (re-run 2026-12-30)

- PASS: `make lint`, `make test-short`, `make test` (`-race -count=1`), web typecheck, Vitest (5/5), web build, `make build`, `make test-managed`, `make image`; clean `git status`; no `node_modules` in `go list ./...`; `npm audit --omit=dev` reports 0 vulnerabilities.
- FAIL as written: `make vuln`. With `GOTOOLCHAIN=go1.27.5` the same scan reports no vulnerabilities.
- Not re-run: `make migrate` twice and `owner create` were exercised only indirectly (managed suite, local smoke test).
- Manual 4.5: the user created venues with different names; the identical-name case is covered by automated tests, not by the manual run.

## Findings

### F1 — Password reset does not stop a login already in progress

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/auth/service.go:121-169; migrations/00004_owners_and_sessions.sql (`create_owner_session`)
- **Detail**: Login reads the password hash in one transaction, runs Argon2id (possibly queueing for a slot), then creates the session in a second transaction without re-checking the hash. If `reset_owner_password` commits in between, a login with the old password still gets a valid session, for up to 30 days. The plan and runbook promise that a reset revokes all sessions. Found by code reading, not reproduced.
- **Fix**: Pass the verified hash to `create_owner_session`; lock the owner row `FOR SHARE` where the hash still matches, insert only then, and map no match to `ErrInvalidCredentials`. Add a regression test.
  - Strength: Closes the race in the database, where the reset is already atomic.
  - Tradeoff: Changes a function signature in 00004; local databases that already applied it need a down/up.
  - Confidence: HIGH — `FOR SHARE` conflicts with the reset's row update.
  - Blind spot: After merge the same change needs a new expand/contract migration, so it is cheapest now.
- **Decision**: FIXED (00004 edited before merge; `create_owner_session` re-checks the verified hash under `FOR SHARE`)

### F2 — Overlong passwords reveal which accounts exist

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: internal/auth/password.go:126-128, 143-149
- **Detail**: For a password over 128 bytes, `Verify` returns immediately for a known email, while `VerifyDummy` truncates and runs a full hash for an unknown one. Reproduced locally with a 200-byte password: 6-11 ms for an existing account, 34-65 ms for a missing one. Violates the plan's no-enumeration requirement.
- **Fix**: In `Login`, reject passwords over `MaxPasswordBytes` with `ErrInvalidCredentials` before the owner lookup. Add a test.
- **Decision**: FIXED (rejected before the lookup; both cases now answer in about 1 ms)

### F3 — Login limiter can be bypassed and can hold too much memory

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/auth/ratelimit.go:75-108; internal/httpapi/auth_handlers.go:54-55; internal/httpapi/security.go:77-88
- **Detail**: (a) The key is the raw email, not the normalized one the plan specifies, so a key can be almost 16 KiB; 4,096 of them hold about 64 MB on a 256 MB machine. (b) The email bucket is created even when the IP is already denied, so one throttled IP can evict a victim's bucket and reset their limit. (c) IPv6 clients are keyed by full address, so one /64 has practically unlimited IP buckets.
- **Fix**: Use `NormalizeEmail` for the key (no email key when invalid), check the IP bucket before touching the email LRU, and key IPv6 by /64.
  - Strength: Three small local edits; restores the bound the plan claims.
  - Tradeoff: IPv6 users sharing a /64 share a bucket.
  - Confidence: HIGH — follows directly from the code.
  - Blind spot: Actual OOM was not reproduced; IPv6 reachability on Fly was not checked.
- **Decision**: FIXED

### F4 — Anyone who knows an owner's email can block their sign-in

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/auth/ratelimit.go:10-17, 75-108
- **Detail**: The email bucket (burst 5, one token per 12 s) is shared by all IPs, and one IP may make 10 attempts a minute, so a single host can use every refilled token. Attempts denied by the email bucket cost no IP token, so polling is free. The owner gets 429 even with the correct password. This is a flaw in the plan's design, implemented as written.
- **Fix A ⭐ Recommended**: Tight bucket per (IP, email), plus a much looser email-wide bucket; charge the IP for denied attempts.
  - Strength: One host can no longer lock out an owner; distributed guessing stays bounded.
  - Tradeoff: More guesses per email are possible from many IPs.
  - Confidence: HIGH — 12-character minimum passwords leave plenty of margin.
  - Blind spot: The email-wide limit needs a chosen number.
- **Fix B**: Accept the risk for the MVP and note it in the runbook.
  - Strength: No code change.
  - Tradeoff: A targeted lockout remains trivial; existing sessions keep working.
  - Confidence: MEDIUM — depends on how exposed owner emails are.
  - Blind spot: None significant.
- **Decision**: FIXED via Fix A (5 per 12 s refill per (IP, email); email-wide burst 50, one per 2 s; denied pair attempts charge the IP). Supersedes the limiter contract in plan Phase 2 §2

### F5 — Slow request bodies and database calls have no deadline

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: cmd/server/main.go (`serveHTTP`); internal/httpapi/json.go:37; internal/auth/service.go; internal/venue/service.go
- **Detail**: S-01 adds the first endpoints that read a body, but the server sets only `ReadHeaderTimeout`. A client can send headers and stall the body, holding a connection indefinitely, before the login limiter runs. Database calls and the Argon2id queue are bounded only by the client disconnecting.
- **Fix**: On the owner API routes only, set a body read deadline through `http.ResponseController` (cleared after decoding) and a request context timeout of about 15 s that returns 503.
  - Strength: Leaves SSE streams alone, unlike a global server timeout.
  - Tradeoff: One more middleware; Neon cold starts must fit in the limit.
  - Confidence: HIGH — F-02's wrappers already implement `Unwrap()`.
  - Blind spot: Neon wake-up time was not measured here.
- **Decision**: FIXED (10 s for the body, 15 s per request, owner API routes only)

### F6 — Server errors look like sign-out, and failed sign-out looks successful

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: web/src/auth/AuthProvider.tsx:36-76; web/src/pages/AppPage.tsx:34-42; internal/httpapi/auth_handlers.go:77-121
- **Detail**: (a) A 5xx or network error on `/auth/me`, for example during a deploy, sends a signed-in owner to `/login`. (b) If the logout request fails, the UI shows the login page but the cookie still works, so a reload signs the owner back in; this matters on a shared device. (c) The server returns 204 even when revoking the session failed. (d) Login revokes the old session before loading the venue, so an error there leaves the owner signed out with an orphaned session.
- **Fix**: Treat only 401 as signed out and add an error state with a retry; keep the owner signed in with a message when logout fails; return 500 when revocation fails; revoke the old session last in login.
  - Strength: The UI reports the real session state.
  - Tradeoff: New UI state, EN/PL strings and tests.
  - Confidence: HIGH — the code paths are explicit.
  - Blind spot: None significant.
- **Decision**: FIXED

### F7 — Several promised tests do not prove what they claim

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Plan Adherence
- **Location**: internal/httpapi/owner_api_test.go:285-466; web/src/App.test.tsx; internal/auth/service_test.go:141-148; internal/auth/password_test.go:93-108
- **Detail**: In the HTTP test, "logout leaves the second device signed in" compares two different owners, because dev1 has re-logged in as `relogin@`. The post-logout 401 is guaranteed because the cookie jar already dropped the cookie. The reset test has only one live session, and the concurrency test never counts rows. Also missing: a smuggled venue id in the JSON body, cookie attributes, the hash cap of 3, expiry past the 30-day limit, and frontend assertions on the logout call and `/bar`. Service-level tests do cover same-owner logout and multi-session reset, so this is a coverage gap, not a known bug.
- **Fix**: Correct the same-owner logout, old-token replay, multi-session reset and row-count checks, then add the missing assertions.
  - Strength: The isolation claims in the plan become actually tested at HTTP level.
  - Tradeoff: Test-only work, no user-visible change.
  - Confidence: HIGH — read directly from the tests.
  - Blind spot: None significant.
- **Decision**: FIXED

### F8 — `make vuln` fails as written

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Success Criteria
- **Location**: Makefile:45-46
- **Detail**: Go picks 1.26.12 to build govulncheck, which cannot load a 1.27.5 module. The target is unchanged from `main`, so S-01 did not cause it, but criterion 2.3 no longer passes as written. With the project toolchain the scan is clean.
- **Fix**: Run it with `GOTOOLCHAIN=go$(go list -m -f '{{.GoVersion}}')` in the Makefile.
- **Decision**: FIXED

### F9 — Missing assets return the HTML page with status 200

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: internal/httpapi/spa.go:31-39
- **Detail**: Reproduced: `/assets/old-hash.js` returns 200 `text/html`. After a deploy, a page requesting an old asset gets HTML instead of a clear 404.
- **Fix**: Return 404 for missing files under `assets/`, with a test.
- **Decision**: FIXED

### F10 — Small input, copy and documentation gaps

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Adherence
- **Location**: internal/venue/service.go:51-58; web/src/pages/AppPage.tsx:140; web/src/i18n/messages.ts; web/src/App.tsx:17-25; CLAUDE.md
- **Detail**: A NUL character in a venue name passes validation and becomes a 500. `maxLength={120}` counts untrimmed UTF-16 units, so some valid names are cut. UI copy exposes internal terms such as "slice S-03". `/bar` calls `/auth/me`, so a signed-in owner's venue name is fetched (not shown), although the plan says never. CLAUDE.md's project state and structure omit S-01 and `web/`.
- **Fix**: Reject control characters with 400, drop the `maxLength` attribute, reword the copy, move `AuthProvider` off `/bar`, and update CLAUDE.md.
- **Decision**: FIXED

## Triage outcome (2026-12-30)

All 10 findings fixed. The verdict table above records the state at review time.

- Re-run after the fixes, all passing: `make lint`, `make test` (`-race -count=1`), web typecheck, Vitest (7/7), `make build`, `make test-managed`, `make image`, `make vuln`, `make migrate`.
- The F1 regression test was checked against a migration without the hash condition and failed as expected.
- Databases that applied 00004 before this change need `app_sys.create_owner_session` recreated from the migration. Neon is unaffected, because 00004 has not been merged.
- Not verified: the 15 s request limit against a real Neon wake-up, and the new error screens in a real browser.
