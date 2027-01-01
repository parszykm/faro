<!-- IMPL-REVIEW-REPORT -->
# Implementation Review: Simulated Lamp Calls and Live FIFO Bar Queue (S-03)

- **Plan**: context/changes/live-fifo-bar-queue/plan.md
- **Scope**: Phases 1–5 of 5 (all automated criteria complete; manual Step 5.7 pending Fly.io deploy)
- **Date**: 2027-01-01
- **Verdict**: NEEDS ATTENTION
- **Findings**: 0 critical, 5 warnings, 4 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| Plan Adherence | PASS |
| Scope Discipline | PASS |
| Safety & Quality | WARNING |
| Architecture | PASS |
| Pattern Consistency | PASS |
| Success Criteria | WARNING |

## Automated Verification Summary

- `make db-up && make migrate` — PASS
- `make lint` (`gofmt -l`, `go vet ./...`, `go vet -tags managed ./...`) — PASS
- `make test-short` — PASS
- `make test` (`-race`, full unit + RLS isolation + catalog drift + round-trip migration + HTTP/SSE + `cmd/lampsim`) — PASS
- `make test-managed` — PASS
- `make web-typecheck` — PASS
- `make web-test` (4 test files, 51/51 tests) — PASS
- `make build` — PASS
- `make image` (`faro:local`, excludes `cmd/lampsim`) — PASS
- `make vuln` (`govulncheck`: 0 vulnerabilities) — PASS
- `git grep -n 'sseprobe\|SSE_PROBE_TOKEN' -- '*.go'` — PASS (empty)

## Findings

### F1 — Exhausted IP can evict `perLamp` rate-limiter LRU before IP limit runs

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/httpapi/device_handlers.go:43-59
- **Detail**: `handleDeviceCall` follows the plan's order by calling `a.deviceLimiter.AllowDevice(secretHash)` (line 43) and `decodeDeviceCall` (line 47) before checking `IsValidated(secretHash)` and `ReserveIPFailure(ipKey)` (lines 53–59). Because `AllowDevice` inserts `secretHash` into `perLamp`'s 4,096-entry LRU (`internal/device/ratelimit.go:70-72`), an attacker from an already-limited IP flooding random 43-char base64url tokens inserts a new entry on every request—evicting legitimate lamps' `perLamp` buckets across all venues (weakening runaway-lamp protection) and spending JSON-parsing CPU—before `ReserveIPFailure` returns `429`. Sibling `LoginLimiter.Allow` (`internal/auth/ratelimit.go:80-95`) avoids this by checking the IP bucket before touching per-identity state.
- **Fix**: Check `validated := a.deviceLimiter.IsValidated(secretHash)` first; when `!validated`, call `ReserveIPFailure(ipKey)` before `AllowDevice(secretHash)` and `decodeDeviceCall(w, r)` (refunding the IP token if `decodeDeviceCall` or `AllowDevice` rejects before authentication, or on valid auth/5xx as today).
  - Strength: Blocks already-exhausted IPs with `429` before touching `perLamp` LRU or reading the body, while preserving NAT immunity for all validated paired lamps and aligning with `LoginLimiter.Allow`.
  - Tradeoff: Requires updating the handler order (and an extra unit test for LRU eviction immunity), plus deciding whether malformed bodies (`400`) from uncached tokens should refund or consume an IP failure token.
  - Confidence: HIGH — exact `perLamp` insertion and IP check order verified directly in `device_handlers.go` and `ratelimit.go`.
  - Blind spot: None significant.
- **Decision**: FIXED

### F2 — SSE stream error logging can emit peer IP via `*net.OpError`

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: internal/httpapi/sse.go:88-91
- **Detail**: `serveVenueStream` logs `a.logger.Warn("venue stream ended", "request_id", RequestID(r.Context()), "err", err)` with the raw error. When a stream write times out (`streamWriteTimeout = 10s`) or drops before context cancellation, `fmt.Fprintf`/`rc.Flush()` returns a `*net.OpError` whose `.Error()` embeds `<local>-><peer_ip:port>`. On Fly.io this exposes the proxy IP, and in any unproxied deployment it logs the client IP directly, violating the `AGENTS.md` rule never to log client IPs.
- **Fix**: Unwrap `*net.OpError` (log `opErr.Err` or a fixed reason string like `"write failed"` / `"write timeout"`) before calling `a.logger.Warn`.
- **Decision**: FIXED

### F3 — `writeInternalError` checks `r.Context().Err()` instead of the operation context

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: internal/httpapi/owner_api.go:170-180
- **Detail**: `writeInternalError` reads only `r.Context().Err()` to decide whether to skip `a.logger.Error` (`context.Canceled`) and whether to respond `503` vs `500`. Two S-03 paths run DB calls on a different context than `r.Context()`: (1) detached contexts (`device_handlers.go:63,81,99`, `bar_access_handlers.go:118,125,137`) use `context.WithoutCancel(r.Context())`, so if the client disconnects and the detached DB query subsequently fails, `writeInternalError` silently suppresses the error log; (2) SSE routes (`session.go:59,68`, `bar_session.go:47,56`, `sse.go:58,75`) bypass `withRequestLimits` and use a local `context.WithTimeout`, so when auth or initial snapshot times out (`context.DeadlineExceeded`), `r.Context().Err()` is `nil` and `writeInternalError` returns `500` instead of `503`.
- **Fix**: Pass the operation `ctx` to `writeInternalError` (or check `ctx.Err()` / `errors.Is(err, context.DeadlineExceeded)` instead of only `r.Context().Err()`) so detached DB failures always log and per-operation timeouts consistently return `503`.
  - Strength: Fixes both silent error suppression on detached writes/revocations and inaccurate `500` responses during DB slowness/cold starts on stream opens.
  - Tradeoff: Touches the signature of `writeInternalError` (or adds a helper `writeOpError(ctx, w, r, msg, err)`) across a handful of call sites.
  - Confidence: HIGH — verified directly across `owner_api.go`, `device_handlers.go`, `bar_access_handlers.go`, `session.go`, `bar_session.go`, and `sse.go`.
  - Blind spot: None significant.
- **Decision**: FIXED

### F4 — Uncaught `JSON.parse` and `NaN` propagation in SSE stream and wait timer

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: web/src/realtime/useVenueStream.ts:43-45,106,122; web/src/bar/waitTime.ts:2-18
- **Detail**: `useVenueStream.ts` calls `JSON.parse(event.data)` inside `"queue"` (line 106) and `"ping"` (line 122) listeners without `try/catch`; a malformed or truncated frame throws an uncaught exception instead of invoking `fail()` to recover. In addition, `clockOffsetMs` (`useVenueStream.ts:43-45`) and `elapsedSeconds` (`waitTime.ts:6-7`) do not check `Number.isFinite`, so an unparseable timestamp yields `NaN` through `Math.max(0, NaN)` and renders `"NaN:NaN"` on `/bar`.
- **Fix**: Wrap both `JSON.parse` calls in `try/catch` (calling `fail()` on invalid JSON) and return `0` in `clockOffsetMs` and `elapsedSeconds` whenever `Date.parse` or `elapsedMs` is not finite.
- **Decision**: FIXED

### F5 — Concurrent `useWakeLock` `acquire()` calls can orphan a `WakeLockSentinel`

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: web/src/bar/useWakeLock.ts:11-30
- **Detail**: `acquire()` checks `lock && !lock.released` before awaiting `navigator.wakeLock.request("screen")`. If `visibilitychange` fires while an initial `request("screen")` promise is still in flight, a second `request("screen")` starts concurrently and later overwrites `lock = acquired`, leaking the first sentinel so it is never released on unmount (including after session revocation).
- **Fix**: Track an `acquiring` boolean guard in `useWakeLock` (and release any acquired sentinel immediately if `disposed || document.visibilityState !== "visible"` after `await`).
- **Decision**: FIXED

### F6 — Stream cookie renewal header emitted before post-subscribe session recheck

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: internal/httpapi/bar_handlers.go:145-148; internal/httpapi/bar_access_handlers.go:158-161
- **Detail**: `handleBarStream` and `handleVenueStream` call `setBarSessionCookie` / `setSessionCookie` before `serveVenueStream` runs the stream capacity check and post-subscribe `recheck`. If the session was revoked in the narrow window between auth middleware and `SubscribeSession` (returning `401`) or the stream cap is hit (`503`), the error response still emits a `Set-Cookie` renewal header.
- **Fix**: Pass an optional `onReady func()` callback into `serveVenueStream` to write the renewal `Set-Cookie` header only after `first, err := snapshot()` succeeds, right before writing the SSE response headers.
- **Decision**: FIXED

### F7 — In-flight `AbortController` requests not aborted on cleanup in `useVenueStream` and `BarScreenPage`

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: web/src/realtime/useVenueStream.ts:151-198; web/src/bar/BarScreenPage.tsx:26-52
- **Detail**: `useVenueStream.ts` does not abort an in-flight `probe()` request or clear its 5 s timeout when the effect cleans up. Similarly, `BarScreenPage.tsx` creates a local `AbortController` and 10 s timeout inside `load()` without aborting it on unmount or when a manual `handleRetry()` supersedes a prior in-flight `load()`.
- **Fix**: Keep the active `AbortController` in a closure/ref and abort it on cleanup (and before starting a superseding `load()`), clearing timeouts in `finally`.
- **Decision**: FIXED

### F8 — Stale `actionFailed` banner after Refresh and missing `preventDefault` in `ConsoleTabs`

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: web/src/bar-access/BarAccessSection.tsx:251-255,314-322; web/src/pages/ConsoleTabs.tsx:52-61
- **Detail**: In `SessionsCard`, clicking Refresh calls `load()` (clearing `loadFailed`) but leaves any prior `actionFailed` revoke error banner visible. In `ConsoleTabs`, the `ArrowLeft`/`ArrowRight` handler omits `e.preventDefault()`, which can scroll horizontally on narrow viewports.
- **Fix**: Call `setActionFailed(false)` in `handleRefresh()` and `e.preventDefault()` in `ConsoleTabs.handleKeyDown`.
- **Decision**: FIXED

### F9 — Real-tablet verification (Step 5.7) pending deploy to Fly.io

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Success Criteria
- **Location**: context/changes/live-fifo-bar-queue/plan.md:599; context/changes/live-fifo-bar-queue/tablet-verification.md
- **Detail**: Manual step 5.7 (`tablet-verification.md` measurements on Android Chrome and physical iPadOS Safari against `https://parszykm-faro.fly.dev`, plus separate Warm/Cold press-to-screen latency samples) is unchecked and `_pending_` because S-03 has not yet been merged and deployed to Fly.io. In addition, `context/foundation/roadmap.md` has an uncommitted working-tree change flipping S-03 from `proposed` to `in-progress`.
- **Fix**: After merging/deploying to Fly.io, execute and record `tablet-verification.md`, check off step 5.7 in `plan.md`, and commit the `roadmap.md` status update before archiving `live-fifo-bar-queue`.
- **Decision**: ACCEPTED — pending Fly.io deploy before archiving S-03
