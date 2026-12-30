<!-- PLAN-REVIEW-REPORT -->
# Plan Review: Lamp Pairing via Code and Table Assignment (S-02)

- **Plan**: `context/changes/lamp-pairing-setup/plan.md`
- **Mode**: Deep
- **Date**: 2026-12-30
- **Verdict**: REVISE -> SOUND (after triage fixes)
- **Findings**: 0 critical, 4 warnings, 2 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| End-State Alignment | PASS |
| Lean Execution | PASS |
| Architectural Fitness | PASS |
| Blind Spots | WARNING -> PASS |
| Plan Completeness | WARNING -> PASS |

## Grounding

`Grounding: 19/19 paths ✓, 7/7 symbols ✓, brief↔plan ✓, Progress↔Phase ✓`

## Findings

### F1 — Sign-out can leak pending pairing code onto `/login`, and `401` on lamp requests is unspecified

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Blind Spots
- **Location**: Phase 4.2 & 4.3 — Pairing link flow / Lamp list & dialog
- **Detail**: `AuthProvider.logout()` (`web/src/auth/AuthProvider.tsx:71-78`) sets `status = "unauthenticated"` before `handleSignOut` (`web/src/pages/AppPage.tsx:85-96`) calls `navigate("/login", { replace: true })`. Forwarding `location.state` on `<Navigate to="/login" replace />` (`AppPage.tsx:82`) would therefore leak a pending pairing code onto `/login` if an owner signs out from onboarding or an open dialog. Additionally, Phase 4.3 did not specify handling HTTP `401` from `GET /api/v1/lamps` or `POST /api/v1/lamps/pair` via `refresh()` (matching `handleCreateVenue` at `AppPage.tsx:119-122`).
- **Fix**: Clear or suppress forwarding `location.state` while signing out in `AppPage`, handle `401` via `refresh()` in both `LampsSection` and `PairLampDialog`, and cover both cases in Vitest.
  - Strength: Closes both Phase 4.2 promises (no code leak across sign-out, full code preservation on expired sessions) using the existing `AppPage.tsx:119-122` pattern.
  - Tradeoff: Two extra test cases and a small guard in `AppPage`.
  - Confidence: HIGH — verified directly in `AuthProvider.tsx:77` and `AppPage.tsx:81-122`.
  - Blind spot: None significant.
- **Decision**: FIXED

### F2 — `AttemptLimiter.Refund` must not use `bucketLRU.getOrCreate` and needs its own mutex + refill-before-cap

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Blind Spots
- **Location**: Phase 3.1 — Failed-attempt limiter
- **Detail**: `bucketLRU` (`internal/auth/ratelimit.go:135-181`) has no internal mutex and `getOrCreate` creates a full bucket while evicting the LRU entry on miss. Calling `getOrCreate` from `Refund` after an eviction could re-insert a fresh bucket and evict another active owner; `Refund` must also refill up to `now` before clamping `tokens + 1` to `burst`.
- **Fix**: Specify in Phase 3.1 that `AttemptLimiter` guards `bucketLRU` with its own `sync.Mutex` and `Refund(key)` performs a lookup-only check (`entries[key]`, no-op on miss) plus `refill(now)` before clamping `tokens + 1` to `burst`.
- **Decision**: FIXED

### F3 — `NormalizeName` / `NormalizeDescription` step order silently accepts `\t`, `\n`, `\r`

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Blind Spots
- **Location**: Phase 2.2 — Lamp service
- **Detail**: Phase 2.2 listed "trim, collapse internal whitespace, require 1–40 code points, reject control characters". In Go, `unicode.IsControl` returns `true` for `\t`, `\n`, and `\r` (rejected by `venue.NormalizeName` at `internal/venue/service.go:52-62`); collapsing whitespace first would convert them to spaces instead of rejecting them.
- **Fix**: Check `unicode.IsControl` before collapsing internal spaces and test `\t`, `\n`, `\r` in Phase 2 unit tests.
- **Decision**: FIXED

### F4 — Unlisted test harnesses and `I18nProvider.tsx` affected by Phase 3 and Phase 4

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Phase 3.2, Phase 4.3
- **Detail**: Making `OwnerAPIConfig.Lamps` and `OwnerAPIConfig.PairingLimiter` required (panicking on nil) breaks `internal/httpapi/spa_test.go:20` and `internal/httpapi/owner_api_test.go:48`. Rendering `LampsSection` (fetching `GET /api/v1/lamps`) in `AppPage` breaks sequential `fetchMock` expectations and `"Your venue is ready"` assertions in `web/src/App.test.tsx:46-83,172-206`. Interpolating `lamp_name` in `lamp_already_paired` requires extending `useI18n().t` in `web/src/i18n/I18nProvider.tsx:16,46`.
- **Fix**: List `internal/httpapi/spa_test.go`, `internal/httpapi/owner_api_test.go`, `web/src/App.test.tsx`, and `web/src/i18n/I18nProvider.tsx` in Phases 3 and 4.
- **Decision**: FIXED

### F5 — Ambiguous `GET /api/v1/lamps` response when owner has no venue

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Phase 3.2 — Handlers and routes
- **Detail**: The `404 venue_not_found` error row sat under `POST /api/v1/lamps/pair`, leaving `GET /api/v1/lamps` unspecified when `sess.VenueID == nil`. `GET /api/v1/venue` (`internal/httpapi/venue_handlers.go:19-22`) returns `404`.
- **Fix**: State explicitly that `GET /api/v1/lamps` returns `404` with `code: "venue_not_found"` when the owner has no venue.
- **Decision**: FIXED

### F6 — `AGENTS.md` omitted from Phase 4.4 documentation updates

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Completeness
- **Location**: Phase 4.4 — Documentation
- **Detail**: `AGENTS.md` and `CLAUDE.md` are separate files in the repository, both documenting project state, CLI commands, and package layout (`AGENTS.md:3,29,38-48`). Phase 4.4 listed `CLAUDE.md` only.
- **Fix**: Include `AGENTS.md` alongside `CLAUDE.md` in Phase 4.4.
- **Decision**: FIXED
