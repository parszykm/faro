<!-- IMPL-REVIEW-REPORT -->
# Implementation Review: Deployment and Runtime Health Baseline (F-02)

- **Plan**: `context/changes/deploy-health-baseline/plan.md`
- **Scope**: Phase 4 of 4 (`8f703ef` on `feat/f02-sse-probe`; Phases 1–3 previously reviewed in `reviews/impl-review.md` and merged in `4b0fa47`)
- **Date**: 2026-12-29
- **Verdict**: NEEDS ATTENTION
- **Findings**: 0 critical, 2 warnings, 2 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| Plan Adherence | WARNING |
| Scope Discipline | PASS |
| Safety & Quality | WARNING |
| Architecture | PASS |
| Pattern Consistency | PASS |
| Success Criteria | WARNING (4.1–4.6 pass; 4.7–4.11 pending post-merge tablet run) |

## Success criteria evidence

Run on 2026-12-29 at `8f703ef`:

- `make lint` (`gofmt`, `go vet ./...`, `go vet -tags managed ./...`): pass.
- `make test TEST_FLAGS=-count=1` (`cmd/server`, `internal/db`, `internal/httpapi`, `internal/sseprobe` with `-race`): pass.
- `make image VERSION=review-p4`: pass.
- Manual items `4.7`–`4.11` remain unchecked (`- [ ]`) as expected prior to merging Phase 4 and running the live tablet session.

## Findings

### F1 — Stale write deadline breaks clean HTTP/1.1 EOF on stream close

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: `internal/sseprobe/probe.go:128-140`
- **Detail**: `send()` calls `rc.SetWriteDeadline(time.Now().Add(writeTimeout))` (10 s) before writing and flushing, and never clears the deadline afterward. Because `defaultPingInterval` (15 s) exceeds `writeTimeout` (10 s), the underlying `net.Conn` carries an expired write deadline during the `[10s, 15s]` window of every ping cycle and continuously after 10 s into any `stall`. When `serveStream` returns via `<-s.closed` (`POST /fail`) or `<-p.stopping` (deploy `SIGTERM`) during those windows, Go's `net/http` runs `w.finishRequest()` (flushing the chunked terminator `0\r\n\r\n`) *before* resetting the connection's write deadline, causing an immediate `i/o timeout` that aborts the backend TCP connection instead of closing cleanly. Existing tests do not catch this because `fail` and shutdown run milliseconds after `state`.
- **Fix**: Clear the write deadline right after `rc.Flush()` succeeds (`rc.SetWriteDeadline(time.Time{})`), set a bounded close deadline on stream exit (e.g. `defer func() { _ = rc.SetWriteDeadline(time.Now().Add(writeTimeout)) }()`), and add a test with a short injected `writeTimeout` verifying clean EOF after the deadline elapses.
  - Strength: Ensures clean HTTP/1.1 chunked termination on `POST /fail` and deploy `SIGTERM` regardless of ping/stall timing, and establishes the right SSE pattern before S-03.
  - Tradeoff: Adds ~6 lines in `probe.go` plus one fast unit test with an injected `writeTimeout`.
  - Confidence: HIGH — verified directly against Go 1.27.5 `net/http/server.go` (`finishRequest` before deadline reset).
  - Blind spot: None significant.
- **Decision**: FIXED

### F2 — Wrong HTTP method on probe paths returns 405 before token check

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Adherence
- **Location**: `internal/sseprobe/probe.go:85-90`
- **Detail**: `Register` mounts method-prefixed patterns (`GET /_probe/{token}/stream`, `POST /_probe/{token}/fail`, `POST /_probe/{token}/stall`). When `SSE_PROBE_TOKEN` is enabled, a request with a mismatched method and an invalid token (e.g., `GET /_probe/wrong/fail`) receives `405 Method Not Allowed` from `ServeMux` before `p.guard` runs, bypassing both the `404` wrong-token contract (Success Criterion 4.1) and the `Cache-Control: no-store` / `Referrer-Policy: no-referrer` headers, while revealing whether the probe is enabled. (The token itself is never leaked or logged.)
- **Fix**: Register path-only patterns under `/_probe/{token}/...` and enforce the expected HTTP method inside `guard(method, next)` after constant-time token verification.
- **Decision**: FIXED

### F3 — Backoff jitter collapses to zero at the 4 s cap

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: `internal/sseprobe/page.html:87-88`
- **Detail**: `base = Math.min(BACKOFF_MAX, BACKOFF_MIN * 2 ** attempt)` followed by `delay = Math.min(BACKOFF_MAX, base * (1 + Math.random() * 0.3))` clamps every delay at `attempt >= 3` to exactly `4000 ms` with zero jitter. Harmless for single-tablet probing, but if copied verbatim into S-03, multiple bar tablets recovering from an outage would synchronize on exact 4 s intervals.
- **Fix**: Keep jitter below the 4 s ceiling at saturation (e.g., `const cap = Math.min(BACKOFF_MAX, base * 1.3); const low = Math.min(base, BACKOFF_MAX * 0.75); const delay = low + Math.random() * (cap - low);`).
- **Decision**: FIXED

### F4 — `architecture.md` §7 has no placeholder for post-tablet recovery results

- **Severity**: 👁️ OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Plan Adherence
- **Location**: `context/foundation/architecture.md:149-165`
- **Detail**: Phase 4 item 4 specifies that `architecture.md` §7 gains the 5 s connect timeout and the measured recovery results. The 5 s connect timeout is present (line 155), but §7 contains no placeholder or pointer to `context/changes/deploy-health-baseline/tablet-verification.md` for the results that will be recorded after the live tablet run.
- **Fix**: Add a one-line note in `architecture.md` §7 referencing `tablet-verification.md` (to be replaced with the measured figures once the tablet run completes).
- **Decision**: FIXED
