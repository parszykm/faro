# Simulated Lamp Calls and Live FIFO Bar Queue (S-03) Implementation Plan

## Overview

Deliver Faro's North Star vertical slice (`S-03`, `live-fifo-bar-queue`): the complete multi-tenant table-call loop from simulated lamps invoking the exact future `ESP32-C3-MINI-1` HTTP contract (`POST /api/v1/device/call`) through atomic PostgreSQL strict-FIFO queuing and deduplication, into a live, venue-scoped Bar Tablet screen (`/bar`) delivered over Server-Sent Events (SSE) with automatic recovery.

This change also introduces revocable bar-tablet pairing/sessions managed from the Owner Console (`Paired Lamps` with live `Idle`/`Calling now` badges + `Bar Tablet Access`), removes the temporary F-02 `internal/sseprobe` diagnostic, and adds a standalone local Lamp Simulator (`cmd/lampsim/`, `make sim`) completely separate from the production Faro binary and Owner Console.

## Current State Analysis

- **Database & RLS (`migrations/00001`–`00005`, `internal/db/`, `internal/dbtest/catalog.go`):**
  - Three-role fail-closed RLS baseline is live on Neon Postgres and CI (`app_migrator`, `app_user`, `app_definer` owning `app_sys`).
  - `public.lamps` (`migrations/00005_lamps.sql:21-69`) enforces `venue_id` nullability/pairing state and `lamps_venue_id_name_key`, grants `app_user` column-level `SELECT` (excluding `device_secret_hash`), and grants `app_definer` `SELECT (id, pairing_code, venue_id, name)` — note that **`app_definer` does not yet have `SELECT (device_secret_hash)`**, and `public.lamps` does not yet have a `UNIQUE (id, venue_id)` constraint for composite foreign keys.
  - `internal/dbtest/catalog.go:54-334` fails CI on any table lacking `ENABLE`+`FORCE` RLS, any `PUBLIC` policy, any `app_user` policy not referencing `app_current_venue_id()`, or any `SECURITY DEFINER` function violating `app_sys` rules.
- **Auth, Rate Limiting & Lamp Domain (`internal/auth/`, `internal/lamp/`):**
  - `internal/lamp/code.go:109-130` generates 32-byte raw device secrets encoded as 43-char `base64.RawURLEncoding` and hashes the decoded 32 raw bytes via `HashDeviceSecret` (`SHA-256`).
  - `internal/auth/ratelimit.go:196-251` provides a mutex-guarded bounded-LRU `AttemptLimiter` with `Reserve`/`Refund` semantics.
  - `cmd/server/lamp_cli.go:99-109` prints registered lamps as structured `lamp N / id / code / [link] / secret` blocks.
- **HTTP API, Server & Temporary Probe (`internal/httpapi/`, `cmd/server/`, `internal/sseprobe/`):**
  - `cmd/server/main.go:165-178` intentionally omits global `ReadTimeout`/`WriteTimeout` so SSE streams survive; ordinary JSON routes opt into `OwnerAPI.withRequestLimits` (`15s` context timeout + `10s` body read deadline in `internal/httpapi/security.go:22-32`), while `responseRecorder` (`internal/httpapi/middleware.go:44-75`) implements `Unwrap()` and `FlushError()` for `http.ResponseController`.
  - `internal/sseprobe/` (`probe.go`, `page.html`, `probe_test.go`) proved 15 s named `ping`, 10 s per-write deadline, `stopping`-channel shutdown, 5 s connect timeout, 45 s silent-stall watchdog, and 0.5–4 s jittered reconnect on Fly.io + iOS Safari, and is scheduled for removal in S-03 (`cmd/server/config.go`, `cmd/server/main.go`, `cmd/server/main_test.go`, `internal/httpapi/spa_test.go`, `docs/runbook.md`, `.env.example`, `AGENTS.md`).
- **Frontend (`web/src/`):**
  - `web/src/App.tsx:21-46` already separates `/bar` outside `AuthProvider` with `defaultTheme = "dark"`.
  - `web/src/pages/BarPairingPage.tsx` is a static unpaired placeholder; `web/src/pages/AppPage.tsx` renders the venue card and `<LampsSection>` without tabs or live call badges.

## Desired End State

1. A paired lamp invoking `POST /api/v1/device/call` with `Authorization: Bearer <device_secret>` (and optional `{"pressed_ms_ago": N}`, clamped to `0–30000 ms`) creates an active call in its single paired venue and appears live on that venue's `/bar` screen in strict FIFO order within `< 2 s` p95 while the database is awake. Known limit: after about 5 idle minutes Neon Free suspends, and the next call also waits for its wake-up (about 4.7 s measured, `docs/runbook.md`).
2. Repeated clicks on an already-waiting lamp return `202 Accepted` without creating duplicate entries, resetting `called_at`, changing FIFO order, or emitting redundant SSE broadcasts. Unknown secrets return `401`; registered-but-unpaired lamps return `403`; neither touches any queue.
3. Paired lamps that have called successfully since the last server restart are never blocked by the per-IP failed-auth limiter, however long ago they last called, even when bad secrets (`401`/`403`) from the same restaurant NAT IP exhaust it. Known limit: a lamp's first call after a restart can still get `429` while such a burst is in progress.
4. Bar staff pair a standalone tablet via a 10-minute one-time link (`/bar/pair#XXXX-XXXX`, `GET` never consumes the code) or manual code entry on `/bar`, receiving a revocable `HttpOnly` cookie (`30d` sliding / `90d` max TTL, `Path=/api/v1/bar`). Revoking a session (or all sessions) from Owner Console immediately closes its open SSE stream and returns the tablet to the unpaired screen.
5. `/bar` defaults to Warm Dark mode, displays `#1` ("Next up") promoted above `#2+`, ticks server-synced wait timers (`MM:SS` under 60 min, `H:MM:SS` from 60 min, negative skew clamped to `00:00`), flips to warm coral-red + `Urgent` badge at `>= 5 min` (`300 s` default, overridable via `ESCALATION_THRESHOLD_SECONDS`), acquires Screen Wake Lock where supported, and recovers automatically from dropped connections, `502` responses, silent stalls, and tablet sleep/wake.
6. Owner Console (`/app`) provides two tabs — `Paired Lamps` (with live `Idle` / `Calling now` badges updated via SSE) and `Bar Tablet Access` (one-time pairing link/code with optional label, active sessions list, single and revoke-all controls) — with no embedded simulator.
7. A standalone local Lamp Simulator (`cmd/lampsim/`, `make sim`, outside the production Docker image) imports `faro lamp create` output (or individual/unknown lamps), shows `/pair#CODE` stickers to pair in Owner Console, and presses lamps via a local proxy to `--target` (`http://127.0.0.1:8080` or `https://parszykm-faro.fly.dev`) with zero CORS changes on production Faro.
8. `internal/sseprobe`, `SSE_PROBE_TOKEN`, and its runbook section are completely removed, and all automated checks plus real-device verification on Android Chrome and physical iPadOS Safari pass.

### Key Discoveries

- `migrations/00005_lamps.sql:67` omits `device_secret_hash` from `app_definer`'s `SELECT` grant — `00006` must grant `SELECT (device_secret_hash) ON public.lamps TO app_definer` while keeping it strictly unreadable by `app_user`.
- Adding `dismissed_at timestamptz NULL` and `WHERE dismissed_at IS NULL` to `active_calls` now keeps `S-04` (`bar-call-dismiss-undo`) purely expand-only with zero index rewrites, and lets `RegisterCall` enforce the `architecture.md` §6 late-retry guard from day one.
- `bar_sessions` can grant `app_user` column-level `SELECT` (excluding `token_hash`) and `DELETE` under `venue_id = public.app_current_venue_id()` so Owner Console listing/revocation runs inside `WithVenue` with zero `app_sys` bypass and zero `CatalogViolations` allowlist entries.
- Putting the bar cookie on `Path: "/api/v1/bar"` cleanly isolates it from `faro_owner_session` (`Path: "/"`), allowing simultaneous Owner Console + Bar Screen testing in one browser without cookie interference.
- `internal/httpapi/middleware.go:44-75` already exposes `Unwrap()` + `FlushError()` on `responseRecorder`, so the production SSE handler can directly adopt `internal/sseprobe/probe.go`'s proven `ResponseController` deadline pattern.

## What We're NOT Doing

- **No call dismissal or Undo (`✓ Handled` / Undo toast)** — deferred to `S-04` (`bar-call-dismiss-undo`); `/bar` in S-03 is a live FIFO display without dismiss buttons, and no throwaway queue-clear CLI is added (the runbook documents a manual SQL reset for test venues).
- **No lamp editing or unpairing** — deferred to `S-05` (`paired-lamp-management`), though `active_calls`'s composite FK `(lamp_id, venue_id)` already guarantees concurrent unpair safety (`23503` → `403`).
- **No simulator inside Owner Console or production Docker image** — the Lamp Simulator lives exclusively in standalone `cmd/lampsim/` (`make sim`), and production Faro adds no CORS headers for `/api/v1/device/call`.
- **No `Disconnect` button on `/bar`** — bar session revocation happens strictly from Owner Console so bar staff cannot accidentally unpair a live tablet mid-shift.
- **No click-count display (`FR-011`) or owner-configurable escalation threshold UI** — threshold is server-fixed (`300 s` default, env-overridable for dev/test only).
- **No multi-instance `LISTEN/NOTIFY` broker yet** — S-03 ships the `EventBroker` interface with the single-instance in-memory hub; scaling beyond 1 Machine swaps `Publish`/`Subscribe` to `LISTEN/NOTIFY` and also needs a cross-instance signal for session revocation, which `SubscribeSession`/`RevokeSession` on the concrete `Hub` handle only within one process.
- **No periodic background DB sweep or keep-warm query** — Neon Free must be able to suspend during idle periods. The resulting cold-start delay misses the PRD's `< 2 s` target, so whether to use an always-warm database must be decided before the first real venue goes live.

## Implementation Approach

1. **Bottom-up strict tenant isolation:** Start with migration `00006` and PostgreSQL integration tests proving cross-venue isolation, composite FK enforcement, atomic deduplication, column-level secret protection, and zero catalog drift before writing application handlers.
2. **Domain services decoupled from HTTP:** Keep `internal/barauth`, `internal/queue`, `internal/realtime`, and `internal/device` clean and testable against `dbtest.New`, with `EventBroker` behind an explicit interface and all publish/revoke signals fired strictly after transaction commit.
3. **Reuse proven F-02 SSE mechanics while deleting `sseprobe`:** Port `probe.go`'s write-deadline/flush/shutdown mechanics and `page.html`'s explicit reconnect + 5 s connect timeout + 45 s watchdog directly into `internal/realtime` and a shared React `useVenueStream` hook, then remove `internal/sseprobe` in the same HTTP phase.
4. **Two isolated web surfaces + separate local simulator:** Keep `/bar` and `/bar/pair` completely outside `AuthProvider`; upgrade `/app` to 2 tabs (`Paired Lamps`, `Bar Tablet Access`); build `cmd/lampsim/` as a standalone Go binary + embedded UI (`make sim`) outside `Dockerfile`.

## Critical Implementation Details

- **SSE routes must bypass `withRequestLimits`:** `OwnerAPI.withRequestLimits` attaches a 15 s request context timeout (`internal/httpapi/security.go:22-32`). `GET /api/v1/bar/stream` and `GET /api/v1/venue/stream` must mount with `withSecurityHeaders(withNoStore(...))` only, use a per-snapshot 10 s sub-context for DB reads, and use `http.NewResponseController(w)` per-write 10 s deadlines (cleared to `time.Time{}` after flush, plus a deferred 10 s deadline for chunked EOF).
- **Subscribe-before-snapshot & post-commit signalling:** Every SSE connection must register with the `EventBroker` hub *before* reading the initial queue snapshot so no commit falls in the gap. Likewise, `RegisterCall` and `RevokeSession`/`RevokeAllSessions` must signal the hub *only after* the PostgreSQL transaction commits. After subscribing, and again before every later snapshot, the streamer must re-check the session, because a revocation between the auth middleware and `SubscribeSession`, or one made by another process (`faro owner reset-password`), never reaches the hub.
- **Device limiter anti-OOM & NAT immunity ordering:** In `POST /api/v1/device/call`, validate the `Authorization: Bearer <token>` format and hash the decoded 32-byte secret via `lamp.HashDeviceSecret` *before* touching any limiter LRU or Postgres (prevents unbounded key sizes / OOM on 256 MB Fly VM). Check the per-lamp token bucket (keyed by 32-byte hash) before Postgres. Check the bounded validated-secret cache (no time expiry; entries leave only on LRU eviction or a later `401`/`403`) so known paired lamps bypass the per-IP failed-auth bucket (`401`/`403`) even during a brute-force burst from the same NAT IP; for uncached secrets, reserve from the per-IP failed-auth bucket before DB lookup and refund on `202` (valid paired lamp), leaving the token consumed on `401` and `403`.
- **Atomic bar pairing exchange & `GET`-safe link:** `POST /api/v1/bar/pair` runs `app_sys.exchange_bar_pairing_code` which executes `DELETE FROM public.bar_pairing_codes AS c WHERE c.code_hash = p_code_hash AND c.expires_at > pg_catalog.now() RETURNING c.venue_id, c.label` (with `public.bar_pairing_codes AS c`) before inserting `bar_sessions`, guaranteeing single-use even under concurrent POSTs. `/bar/pair#XXXX-XXXX` keeps the code in the URL fragment (never sent to the server) and requires an explicit Confirm button click to trigger `POST /api/v1/bar/pair`.
- **Stale fetch & truthful `401` handling on frontend:** Both `LampsSection` and `/bar` must guard async fetches with monotonic request IDs and treat *only* HTTP `401` as unpaired/signed-out; transient `5xx` or network errors (e.g., during Fly deploy) must keep the screen in `Reconnecting…` / Retry rather than booting the user out.

---

## Phase 1: Database Schema, RLS, and `app_sys` Functions

### Overview

Introduce `migrations/00006_live_queue_and_bar_access.sql` defining `active_calls`, `bar_pairing_codes`, `bar_sessions`, the `lamps(id, venue_id)` unique constraint, `app_definer` device-secret read grant, and the four runtime `app_sys` `SECURITY DEFINER` functions, backed by comprehensive PostgreSQL isolation, concurrency, catalog-drift, and round-trip migration tests.

### Changes Required:

#### 1. Migration `00006` — Queue & Bar Access Schema

**File**: `migrations/00006_live_queue_and_bar_access.sql`

**Intent**: Create the tenant-isolated live queue and bar-tablet auth persistence layer with expand-only compatibility for S-04/S-05 and zero RLS/catalog guard violations.

**Contract**:
- `ALTER TABLE public.lamps ADD CONSTRAINT lamps_id_venue_id_key UNIQUE (id, venue_id);`
- `GRANT SELECT (device_secret_hash) ON public.lamps TO app_definer;` (never granted to `app_user`).
- `public.active_calls (id uuid PK, venue_id uuid NOT NULL, lamp_id uuid NOT NULL, called_at timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), dismissed_at timestamptz NULL)` with composite FK `(lamp_id, venue_id) REFERENCES public.lamps (id, venue_id)`, partial unique index `active_calls_lamp_active_key ON (lamp_id) WHERE dismissed_at IS NULL`, FIFO index `active_calls_venue_fifo_idx ON (venue_id, called_at ASC, created_at ASC, id ASC) WHERE dismissed_at IS NULL`, and dismissed index `active_calls_lamp_dismissed_idx ON (lamp_id, dismissed_at DESC) WHERE dismissed_at IS NOT NULL`.
  - `ENABLE` + `FORCE ROW LEVEL SECURITY`; policies `active_calls_tenant_select` (`FOR SELECT TO app_user USING (venue_id = public.app_current_venue_id())`) and `active_calls_tenant_insert` (`FOR INSERT TO app_user WITH CHECK (venue_id = public.app_current_venue_id())`); `GRANT SELECT, INSERT ON public.active_calls TO app_user`.
- `public.bar_pairing_codes (id uuid PK, venue_id uuid NOT NULL UNIQUE REFERENCES public.venues (id) ON DELETE CASCADE, code_hash bytea NOT NULL UNIQUE CHECK (octet_length(code_hash) = 32), label text CHECK (label = btrim(label) AND length(label) BETWEEN 1 AND 40), created_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL)`.
  - `ENABLE` + `FORCE ROW LEVEL SECURITY`; `SELECT, INSERT, UPDATE, DELETE` policies and grants exclusively to `app_definer` (zero `app_user` access).
- `public.bar_sessions (id uuid PK, venue_id uuid NOT NULL REFERENCES public.venues (id) ON DELETE CASCADE, token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32), label text CHECK (label = btrim(label) AND length(label) BETWEEN 1 AND 40), created_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL, absolute_expires_at timestamptz NOT NULL CHECK (absolute_expires_at >= expires_at), last_seen_at timestamptz NOT NULL DEFAULT now())`, indexed on `(venue_id, created_at DESC)` and `(expires_at)`.
  - `ENABLE` + `FORCE ROW LEVEL SECURITY`; `app_definer` gets `SELECT, INSERT, UPDATE, DELETE` (`USING (true)`/`WITH CHECK (true)`); `app_user` gets `bar_sessions_tenant_select` and `bar_sessions_tenant_delete` scoped to `venue_id = public.app_current_venue_id()`, with **column-level** `GRANT SELECT (id, venue_id, label, created_at, expires_at, last_seen_at)` (never `token_hash`) and `GRANT DELETE` on `public.bar_sessions`.
- Four `app_sys` `SECURITY DEFINER` functions (owned by `app_definer`, `SET search_path = pg_catalog, pg_temp`, `REVOKE ALL FROM PUBLIC`, `GRANT EXECUTE TO app_user`):
  - `app_sys.authenticate_device(p_secret_hash bytea) RETURNS TABLE (lamp_id uuid, venue_id uuid)`
  - `app_sys.create_bar_pairing_code(p_id uuid, p_code_hash bytea, p_label text, p_expires_at timestamptz) RETURNS void` — requires `public.app_current_venue_id() IS NOT NULL` (raises `42501`), deletes any existing code for the venue, inserts the new row.
  - `app_sys.exchange_bar_pairing_code(p_code_hash bytea, p_session_id uuid, p_token_hash bytea, p_expires_at timestamptz, p_absolute_expires_at timestamptz) RETURNS TABLE (venue_id uuid, venue_name text, label text)` — atomically deletes the matching unexpired code (`DELETE ... RETURNING`), prunes expired `bar_sessions` for that venue, inserts the new `bar_sessions` row, and joins `public.venues` for `venue_name`. Alias every table and qualify every column in this function and in `authenticate_device` / `authenticate_bar_session`: unqualified `venue_id`, `label` or `expires_at` is ambiguous with the `RETURNS TABLE` output columns in PL/pgSQL and fails at run time.
  - `app_sys.authenticate_bar_session(p_token_hash bytea) RETURNS TABLE (session_id uuid, venue_id uuid, venue_name text, label text, expires_at timestamptz, refreshed boolean)` — validates unexpired session, slides `expires_at` by `LEAST(v_now + INTERVAL '30 days', absolute_expires_at)` when `last_seen_at < v_now - INTERVAL '1 hour'`.
- Full `-- +goose Down` section dropping functions, tables, grant, and `lamps_id_venue_id_key` in reverse dependency order.

#### 2. Database Isolation, Concurrency & Catalog Tests

**File**: `internal/db/queue_bar_test.go`

**Intent**: Verify fail-closed RLS, column-level secret hiding, atomic deduplication, composite FK rejection of cross-venue/unpaired inserts, and atomic single-use bar code exchange directly against PostgreSQL.

**Contract**:
- `TestActiveCallsIsolation`: Venue A cannot `SELECT` or `INSERT` calls for Venue B; inserting a call with Venue A's context for Venue B's lamp or an unpaired lamp fails with FK violation (`23503`); `INSERT ... ON CONFLICT (lamp_id) WHERE dismissed_at IS NULL DO NOTHING` preserves the first `called_at` under concurrent inserts; `app_user` still cannot read `lamps.device_secret_hash` while `app_sys.authenticate_device` returns `(lamp_id, NULL)` for unpaired and `(lamp_id, venue_id)` for paired lamps.
- `TestBarAccessIsolation`: `app_user` has zero direct access to `bar_pairing_codes` and cannot read `bar_sessions.token_hash` (`SELECT *` fails); `create_bar_pairing_code` without venue raises `42501` and replaces a prior unused code; concurrent `exchange_bar_pairing_code` calls produce exactly one session; Venue A cannot list or delete Venue B's `bar_sessions`; expired codes and expired sessions are rejected; `authenticate_bar_session` refreshes sliding TTL after 1 hour capped at `absolute_expires_at`.
- Existing `TestCatalog_Clean` (`internal/db/catalog_test.go`) and `TestMigrate_RoundTrip` (`internal/db/migrate_test.go`) automatically cover `00006` without allowlist additions.

### Success Criteria:

#### Automated Verification:

- Migration applies cleanly to local dev DB: `make migrate`
- Catalog drift, round-trip migration, and new DB isolation tests pass with race detector: `make test TEST_FLAGS='-run "TestCatalog|TestMigrate|TestIsolation|TestLampsIsolation|TestActiveCallsIsolation|TestBarAccessIsolation"'`
- Managed non-superuser Postgres verification passes: `make test-managed`
- Go formatting and vet pass: `make lint`

#### Manual Verification:

- Inspect `migrations/00006_live_queue_and_bar_access.sql` to verify zero `PUBLIC` grants/policies, `device_secret_hash` and `token_hash` excluded from `app_user`, and full backward compatibility with the previous binary.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation before proceeding to Phase 2.

---

## Phase 2: Backend Domain Services (`barauth`, `queue`, `realtime`, `device`)

### Overview

Build the domain services cleanly separated from HTTP transport: bar tablet pairing and session management, strict-FIFO call queue with deduplication and `pressed_ms_ago` clamping, live lamp call status on `lamp.Service.List`, the `EventBroker` interface and in-memory hub with revocation disconnect and connection caps, and the NAT-safe two-tier device rate limiter.

### Changes Required:

#### 1. Bar Tablet Auth Service

**File**: `internal/barauth/service.go`, `internal/barauth/service_test.go`

**Intent**: Manage 10-minute one-time bar pairing codes, 30d/90d revocable bar sessions, optional session labels (`1..40` runes via `lamp.NormalizeName` / same invisible-char stripping), and tenant-scoped listing/revocation.

**Contract**:
- Constants: `PairingCodeTTL = 10 * time.Minute`, `SessionSlidingTTL = 30 * 24 * time.Hour`, `SessionMaxTTL = 90 * 24 * time.Hour`, `SessionTokenBytes = 32`.
- Sentinel errors: `ErrInvalidCode`, `ErrInvalidLabel`, `ErrCodeNotFoundOrExpired`, `ErrUnauthenticated`, `ErrSessionNotFound`.
- Methods on `(*Service)`:
  - `CreatePairingCode(ctx, venueID, rawLabel) (PairingCode, error)` — generates 8-char Crockford base32 code (`lamp.GeneratePairingCode`), hashes canonical code via SHA-256, stores via `WithVenue` → `app_sys.create_bar_pairing_code`, returns raw code (formatted `XXXX-XXXX` at HTTP layer) + `ExpiresAt` + `Label`.
  - `ExchangePairingCode(ctx, rawCode) (RawSession, error)` — normalizes code (`lamp.NormalizePairingCode`), hashes it, generates 32-byte raw token (`base64.RawURLEncoding` + SHA-256 of raw bytes), calls `WithoutVenue` → `app_sys.exchange_bar_pairing_code`, returns raw cookie token + `Session` metadata.
  - `Authenticate(ctx, rawToken) (Session, error)` — decodes 32-byte base64url token, calls `WithoutVenue` → `app_sys.authenticate_bar_session`.
  - `ListSessions(ctx, venueID) ([]SessionInfo, error)` — runs inside `WithVenue`, queries non-expired `public.bar_sessions` (explicit 6 columns, never `token_hash`) ordered by `created_at DESC, id DESC`.
  - `RevokeSession(ctx, venueID, sessionID) error` — runs inside `WithVenue`, deletes matching row by `id` (returns `ErrSessionNotFound` if 0 rows affected).
  - `RevokeAllSessions(ctx, venueID) ([]uuid.UUID, error)` — runs inside `WithVenue`, executes `DELETE FROM public.bar_sessions RETURNING id` so callers can close every revoked session's open SSE stream after commit.
- Unit & PostgreSQL integration tests covering cross-venue isolation, single-use race, label normalization, expiry, sliding refresh, and revoke single/all.

#### 2. Strict FIFO Queue Service & Lamp Active Status

**File**: `internal/queue/service.go`, `internal/queue/service_test.go`

**Intent**: Implement device-authenticated call registration with `pressed_ms_ago` clamping (`0–30000 ms`), atomic FIFO deduplication, late-retry guard, and strict-FIFO active queue snapshots with the fixed escalation threshold.

**Contract**:
- Constants: `DefaultEscalationThreshold = 5 * time.Minute` (`300s`), `MaxPressedAgo = 30 * time.Second`.
- Sentinel errors: `ErrUnknownDevice`, `ErrUnpairedLamp`.
- `DeviceIdentity { LampID uuid.UUID; VenueID db.VenueID }`, `ActiveCall { ID, LampID uuid.UUID; TableName, Description string; CalledAt time.Time }`, `Snapshot { ServerTime time.Time; EscalationThresholdSeconds int; Calls []ActiveCall }`.
- Methods on `(*Service)`:
  - `AuthenticateDevice(ctx, secretHash []byte) (DeviceIdentity, error)` — calls `WithoutVenue` → `app_sys.authenticate_device`; maps 0 rows → `ErrUnknownDevice`, NULL `venue_id` → `ErrUnpairedLamp`, paired → `DeviceIdentity`.
  - `RegisterCall(ctx, dev DeviceIdentity, pressedAgo time.Duration) (created bool, err error)` — clamps `pressedAgo` to `[0, 30s]`; inside `WithVenue(ctx, dev.VenueID, ...)`, computes `called_at := pg_catalog.now() - make_interval(...)` in PostgreSQL, checks late-retry guard (`EXISTS (... WHERE lamp_id = $1 AND dismissed_at IS NOT NULL AND dismissed_at >= v_called_at)`), executes `INSERT INTO public.active_calls (...) VALUES (...) ON CONFLICT (lamp_id) WHERE dismissed_at IS NULL DO NOTHING RETURNING id`, maps FK violation `23503` to `ErrUnpairedLamp`. Does NOT publish inside the transaction; returns `created` so the caller (or service after `WithVenue` returns) publishes strictly after commit.
  - `ListActive(ctx, venueID) (Snapshot, error)` — runs inside `WithVenue`, joins `active_calls` with `public.lamps` (`l.id, l.name, l.description`) `WHERE c.dismissed_at IS NULL ORDER BY c.called_at ASC, c.created_at ASC, c.id ASC`, returning DB `now()` as `ServerTime` plus `EscalationThresholdSeconds`.
- Integration tests against PostgreSQL verifying strict FIFO order, `pressed_ms_ago` backdating and clamping (negative → 0, `> 30s` → `30s`), repeated-click deduplication (including concurrent goroutines and delayed earlier `pressed_ms_ago` not altering existing `called_at`), late-retry guard against a pre-seeded `dismissed_at`, and cross-venue isolation.

**File**: `internal/lamp/service.go`, `internal/lamp/service_test.go`

**Intent**: Expose each paired lamp's current active call timestamp in `lamp.Service.List` so Owner Console can render accurate `Idle` / `Calling now` badges.

**Contract**:
- Add `ActiveCallAt *time.Time` to `lamp.Lamp`.
- Update `Service.List` to `LEFT JOIN public.active_calls c ON c.lamp_id = l.id AND c.dismissed_at IS NULL` (explicit columns only, still strictly inside `WithVenue`), scanning nullable `c.called_at` into `ActiveCallAt`.
- Add test in `internal/lamp/service_test.go` asserting `ActiveCallAt` is nil when idle, populated when calling, and isolated per venue.

#### 3. Realtime `EventBroker` & In-Memory Hub

**File**: `internal/realtime/broker.go`, `internal/realtime/hub.go`, `internal/realtime/hub_test.go`

**Intent**: Provide the horizontal-scaling `EventBroker` seam (`architecture.md` §7) plus an in-memory hub that coalesces per-venue queue updates, enforces per-venue (`20`) and global (`200`) SSE stream caps, and immediately disconnects open streams when a session is revoked.

**Contract**:
- `EventBroker` interface:
  - `Publish(ctx context.Context, venue db.VenueID) error`
  - `Subscribe(ctx context.Context, venue db.VenueID) (<-chan struct{}, func(), error)`
- `ErrStreamLimitReached` sentinel error.
- `Hub` implementing `EventBroker` plus session-aware stream registration:
  - `NewHub(cfg HubConfig) *Hub` with defaults `MaxPerVenue = 20`, `MaxGlobal = 200`.
  - `SubscribeSession(ctx context.Context, venue db.VenueID, sessionID uuid.UUID) (updates <-chan struct{}, revoked <-chan struct{}, unsub func(), err error)` — atomically checks per-venue and global caps under `sync.Mutex`, allocates a 1-buffered coalescing `updates` channel and unbuffered `revoked` channel, returns idempotent `unsub`.
  - `Publish` does non-blocking send (`select { case ch <- struct{}{}: default: }`) to all subscribers of `venue` (never blocks on slow clients).
  - `RevokeSession(sessionID uuid.UUID)` / `RevokeSessions(sessionIDs []uuid.UUID)` — closes `revoked` channel(s) once and removes them from the session index.
- Race-tested unit tests (`go test -race`) for coalescing bursts, venue isolation, per-venue/global cap enforcement + release on `unsub`, idempotent `unsub`, and immediate `revoked` signal on single/multi-session revocation.

#### 4. NAT-Safe Device Rate Limiter

**File**: `internal/device/ratelimit.go`, `internal/device/ratelimit_test.go`

**Intent**: Protect PostgreSQL and the 256 MB Fly Machine from runaway lamps and secret-guessing bursts while guaranteeing that previously validated paired lamps behind one restaurant NAT IP are never blocked by the per-IP limit.

**Contract**:
- Defaults: `PerLampBurst = 10`, `PerLampRefill = 2 * time.Second`, `IPFailBurst = 15`, `IPFailRefill = 4 * time.Second`, `MaxEntries = 4096`. The validated-secret cache has no TTL: a table lamp is often pressed less than every 10 minutes, and the cache only skips the IP limiter while every call is still authorized in PostgreSQL.
- `Limiter` methods (all mutex-guarded, bounded-LRU, accepting fixed 32-byte `[32]byte` secret hash and normalized `ipKey` string):
  - `AllowDevice(secretHash [32]byte) (allowed bool, retryAfter time.Duration)` — checks/consumes the per-lamp token bucket before DB lookup.
  - `IsValidated(secretHash [32]byte) bool` — returns true if `secretHash` is present in the bounded LRU.
  - `MarkValidated(secretHash [32]byte)` — records `secretHash` or moves it to the front of the LRU.
  - `ForgetValidated(secretHash [32]byte)` — removes `secretHash` after a `401`/`403`.
  - `ReserveIPFailure(ipKey string) (allowed bool, retryAfter time.Duration)` / `RefundIPFailure(ipKey string)` — reserve-before-lookup on uncached secrets; refunded when DB lookup confirms a valid paired lamp (`202`), left consumed on `401` (unknown) and `403` (unpaired).
- Unit tests proving: per-lamp burst/refill, per-IP failed-auth exhaustion blocking new unknown/unpaired secrets while **100+ previously validated paired lamps behind the exact same IP continue succeeding without `429`, including after hours without a call (fake clock)**, `ForgetValidated` removing the bypass, bounded LRU eviction safety, and `RefundIPFailure` not inserting evicted keys.

### Success Criteria:

#### Automated Verification:

- All unit and PostgreSQL integration tests pass with `-race`: `make test`
- Short unit tests pass without DB: `make test-short`
- Formatting and vet pass: `make lint`

#### Manual Verification:

- Review `internal/queue/service.go` and `internal/device/ratelimit.go` to confirm `Publish` is never invoked before transaction commit and no raw device secrets or pairing codes are logged.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation before proceeding to Phase 3.

---

## Phase 3: HTTP API, SSE Streams, and `internal/sseprobe` Removal

### Overview

Expose the external device ingestion endpoint (`POST /api/v1/device/call`), the bar tablet pairing/queue/SSE endpoints (`/api/v1/bar/...`), and the Owner Console bar-access and live venue-status endpoints (`/api/v1/bar-access/...`, `/api/v1/venue/stream`), wire `ESCALATION_THRESHOLD_SECONDS` in `cmd/server/`, and remove `internal/sseprobe` and `SSE_PROBE_TOKEN` cleanly.

### Changes Required:

#### 1. Device Call HTTP Handler

**File**: `internal/httpapi/device_handlers.go`, `internal/httpapi/device_handlers_test.go` (in `httpapi`, because the handler needs its unexported `clientIP`, `writeError` and `withRequestLimits`, and `internal/device` importing `httpapi` would create a cycle; `internal/device` holds only the limiter)

**Intent**: Implement `POST /api/v1/device/call` matching the stateless `ESP32-C3-MINI-1` contract without CSRF/cookies, enforcing strict auth, body validation, rate limiting, and post-commit broker publish.

**Contract**:
- Route: `POST /api/v1/device/call` (wrapped in security headers + `no-store` + `withRequestLimits`, **no** `requireSameOrigin`, **no** session cookies).
- Auth header: `Authorization: Bearer <device_secret>`. Missing/malformed header or secret failing `lamp.HashDeviceSecret` (strictly 32 decoded bytes, rejecting overlong tokens before LRU/DB) charges IP failed-auth bucket (returning `429` + `Retry-After` if exhausted) and returns `401 Unauthorized`.
- Body: empty body (`Content-Length == 0` / `EOF`) OR `application/json` (max 4 KiB) accepting optional `{"pressed_ms_ago": <int>}`. Clamp any integer to `0–30000 ms` (negative → `0`); reject only malformed JSON, a non-JSON content type, or a non-integer value with `400`. **Ignore unknown fields**, so newer firmware sending telemetry (`battery_mv`, `rssi`, `architecture.md` §6) never loses a call. The shared `decodeJSON` rejects unknown fields and empty bodies, so this route needs its own decoder, which must also clear the read deadline after reading the body.
- Rate limiting & lookup sequence:
  1. `AllowDevice(secretHash)` → if denied, `429` + `Retry-After` (before DB).
  2. `cached := IsValidated(secretHash)`. If `!cached`, `ReserveIPFailure(ipKey)` → if denied, `429` + `Retry-After` (before DB).
  3. `queue.AuthenticateDevice(ctx, secretHash[:])`:
     - `ErrUnknownDevice` → `401` (IP token stays consumed; `ForgetValidated(secretHash)`).
     - `ErrUnpairedLamp` → `403` (IP token stays consumed; `ForgetValidated(secretHash)`).
     - Paired → `MarkValidated(secretHash)`, and if `!cached` call `RefundIPFailure(ipKey)`.
  4. `created, err := queue.RegisterCall(ctx, dev, pressedAgo)` → `ErrUnpairedLamp` (`23503` race) → `ForgetValidated(secretHash)` + `403`; other DB error → `500`/`503`.
  5. If `created`, call `broker.Publish(ctx, dev.VenueID)` (best-effort log on error; call is already durable in DB).
  6. Respond `202 Accepted` with compact JSON `{"status":"accepted"}`.
- Never log `Authorization` header, raw secret, or IP.

#### 2. Bar Tablet & Owner Bar-Access HTTP + SSE Handlers

**File**: `internal/httpapi/bar_session.go`, `internal/httpapi/bar_handlers.go`, `internal/httpapi/bar_access_handlers.go`, `internal/httpapi/sse.go`

**Intent**: Wire bar tablet pairing, bar cookie middleware, queue snapshot + SSE stream, and owner bar-access management + live venue SSE stream.

**Contract**:
- **Bar cookie (`bar_session.go`)**: name `faro_bar_session`, `Path: "/api/v1/bar"`, `HttpOnly: true`, `Secure: cookieSecure`, `SameSite: Lax`. `requireBarSession` authenticates cookie via `barauth.Authenticate`, refreshes cookie if `sess.Refreshed`, attaches `barauth.Session` to context, returns `401` on `barauth.ErrUnauthenticated`.
- **Bar tablet routes (`bar_handlers.go`)**:
  - `POST /api/v1/bar/pair` (`api` + `requireSameOrigin`, no auth cookie required): validates 8-char Crockford code (`400 invalid_pairing_code` before limiter), reserves per-IP `barPairingLimiter` (`AttemptLimiter`, burst 10, refill 30s; `429 too_many_attempts` + `Retry-After`), exchanges code via `barauth.ExchangePairingCode` (`404 invalid_or_expired_code` leaves token consumed; valid or 5xx refunds token), sets `faro_bar_session` cookie, returns `200 {"venue":{"id","name"},"session":{"id","label","expires_at"}}`.
  - `GET /api/v1/bar/queue` (`api` + `requireBarSession`): returns `200 {"venue":{"id","name"},"server_time":"...","escalation_threshold_seconds":300,"calls":[...]}`.
  - `GET /api/v1/bar/stream` (`withSecurityHeaders(withNoStore(requireBarSession(...)))` — **NO `withRequestLimits`**): calls shared SSE streamer (`sse.go`).
- **Owner bar-access & live status routes (`bar_access_handlers.go`, `lamp_handlers.go`)**:
  - `GET /api/v1/lamps`: extend `lampDTO` with `active_call_at *time.Time` (`"active_call_at": null | "2026-..."`).
  - `POST /api/v1/bar-access/codes` (`api` + `requireSameOrigin` + `requireOwnerSession`): requires venue (`404 venue_not_found`), optional `{"label":"..."}` (`400 invalid_label`), returns `201 {"code":"XXXX-XXXX","label":"...","expires_at":"..."}`.
  - `GET /api/v1/bar-access/sessions` (`api` + `requireOwnerSession`): requires venue (`404 venue_not_found`), returns `200 {"sessions":[{"id","label","created_at","last_seen_at","expires_at"}]}`.
  - `DELETE /api/v1/bar-access/sessions/{id}` (`api` + `requireSameOrigin` + `requireOwnerSession`): parses UUID (`400`), deletes under `WithVenue` (`404 session_not_found`), calls `hub.RevokeSession(id)` after commit, returns `204`.
  - `DELETE /api/v1/bar-access/sessions` (`api` + `requireSameOrigin` + `requireOwnerSession`): deletes all venue bar sessions under `WithVenue`, calls `hub.RevokeSessions(ids)` after commit, returns `204`.
  - `GET /api/v1/venue/stream` (`withSecurityHeaders(withNoStore(requireOwnerSession(...)))` — **NO `withRequestLimits`**): requires venue (`404`), streams the same `queue` + `ping` SSE events scoped to the owner's venue and the owner session's `ID`.
  - `handleLogout` has no session in its context and `auth.Logout` returns only an error, so it first calls `auth.Authenticate` with the cookie token to get the session `ID`, then `Logout`, then `hub.RevokeSession(id)` after commit. If `Authenticate` fails, it still runs `Logout` and skips the hub signal. `handleLogin` does the same when it revokes the previous cookie's session.
- **Shared SSE streamer (`sse.go`)**:
  - Calls `hub.SubscribeSession(r.Context(), venueID, sessionID)` *before* initial DB snapshot; maps `realtime.ErrStreamLimitReached` to `503` + `Retry-After: 5`.
  - Takes a `recheck(ctx) error` callback (`barauth.Authenticate` or `auth.Authenticate` with the request's cookie token) and runs it after subscribing and before *every* snapshot, inside the same `10s` DB sub-context. Before the first event, an unauthenticated result returns `401`; later, any error ends the stream and the client reconnects. Pings never run it.
  - Stream routes always re-set the session cookie with the current `ExpiresAt` when they open, because in-stream re-checks can use up the hourly sliding refresh without being able to send a cookie.
  - Headers: `Content-Type: text/event-stream`, `Cache-Control: no-store`, `X-Accel-Buffering: no`.
  - Uses `http.NewResponseController(w)` with `10s` per-write deadline (cleared to `time.Time{}` after flush; deferred `10s` deadline on exit), sends initial `event: queue`, emits `event: ping` (`{"server_time":"..."}`) every `15s` without touching DB, re-reads snapshot on `<-updates` with a `10s` DB sub-context, and returns cleanly on `<-revoked`, `<-stopping`, or `<-r.Context().Done()`.

#### 3. Server Wiring, Config & `internal/sseprobe` Removal

**File**: `internal/httpapi/owner_api.go`, `cmd/server/config.go`, `cmd/server/main.go`, `internal/sseprobe/*` (delete)

**Intent**: Wire the new services, hub, limiters, and `ESCALATION_THRESHOLD_SECONDS` env var into `bin/faro`, and completely delete the temporary F-02 `sseprobe` package and `SSE_PROBE_TOKEN` config.

**Contract**:
- `cmd/server/config.go`: remove `probeToken` / `SSE_PROBE_TOKEN` / `sseprobe` import; add optional `ESCALATION_THRESHOLD_SECONDS` (positive integer, default `300`, max `86400`; fail startup on invalid value).
- `cmd/server/main.go`: remove `sseprobe` wiring and usage line; construct `barauth.Service`, `queue.Service`, `realtime.Hub`, `device.Limiter`, `barPairingLimiter`, and pass them + `stopping` into `httpapi.OwnerAPIConfig`.
- Delete `internal/sseprobe/probe.go`, `internal/sseprobe/page.html`, and `internal/sseprobe/probe_test.go`.
- Update existing test harnesses (`cmd/server/main_test.go`, `internal/httpapi/owner_api_test.go`, `internal/httpapi/spa_test.go`) for the new `OwnerAPIConfig` fields, removing `sseprobe` imports/tests while **preserving** `TestServeHTTP_ShutdownWithOpenStream` against the real `/api/v1/bar/stream` SSE endpoint!

#### 4. HTTP & SSE Integration Tests

**File**: `internal/httpapi/bar_queue_api_test.go`

**Intent**: Prove end-to-end HTTP + SSE behavior, cross-tenant isolation, NAT immunity, and instant revocation disconnect against real PostgreSQL (`dbtest.New`) and real TCP (`httptest.NewServer`).

**Contract**:
- Cross-venue isolation: Venue A's bar session and owner stream never receive Venue B's calls; Venue A's owner cannot list or revoke Venue B's bar sessions; unpaired lamp (`403`) and unknown secret (`401`) never enter any queue.
- Device contract: `POST /api/v1/device/call` with valid secret → `202` and immediate SSE `queue` event on `/api/v1/bar/stream` and `/api/v1/venue/stream`; repeated click → `202` with unchanged `called_at` and no duplicate SSE event; `pressed_ms_ago` orders earlier press first and clamps `> 30000` and negative values; a body with unknown fields still returns `202`; NAT test: exhausting IP failed-auth bucket with invalid secrets returns `429` for new unknown secrets while 5 already-validated paired lamps from the same `Fly-Client-IP` continue returning `202`.
- Bar access & revocation: `POST /api/v1/bar/pair` sets `faro_bar_session` with `Path=/api/v1/bar`, `HttpOnly`, `SameSite=Lax`; second exchange of same code fails (`404`); CSRF check rejects cross-origin POST; revoking session via `DELETE /api/v1/bar-access/sessions/{id}` (and revoke-all) closes open `/api/v1/bar/stream` immediately and subsequent `GET /api/v1/bar/queue` returns `401`; a session deleted directly in the database (no hub signal) receives no further `queue` event and its stream ends on the next change; owner logout closes that session's `/api/v1/venue/stream`.
- Graceful shutdown: open `/api/v1/bar/stream` closes cleanly in `< 1 s` when `stopping` closes.

### Success Criteria:

#### Automated Verification:

- Full Go suite passes with `-race`: `make test`
- Managed Postgres verification passes: `make test-managed`
- Lint and vet pass: `make lint`
- No leftover `sseprobe` or `SSE_PROBE_TOKEN` references in Go code: `git grep -n 'sseprobe\|SSE_PROBE_TOKEN' -- '*.go'` returns empty

#### Manual Verification:

- Start local Postgres + `bin/faro serve`, pair a lamp, create a bar pairing code via API/curl, open `/api/v1/bar/stream` with `curl -N`, trigger `POST /api/v1/device/call`, and confirm `event: queue` arrives immediately and `event: ping` ticks every 15 s.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation before proceeding to Phase 4.

---

## Phase 4: Frontend — Bar Tablet Screen (`/bar`, `/bar/pair`) and Owner Console Tabs

### Overview

Build the Warm Dark live Bar Queue screen (`/bar`) with proven F-02 SSE recovery, the `GET`-safe `/bar/pair#CODE` confirmation flow + manual code entry, and the two-tab Owner Console (`Paired Lamps` with live `Idle`/`Calling now` badges via SSE + `Bar Tablet Access`), complete with EN/PL translations and Vitest coverage.

### Changes Required:

#### 1. API Client & Shared SSE Reconnect Hook

**File**: `web/src/api/client.ts`, `web/src/realtime/useVenueStream.ts`, `web/src/realtime/useVenueStream.test.ts`

**Intent**: Extend the typed API client for bar access/queue endpoints and encapsulate the F-02 proven SSE reconnect, watchdog, and `401`-probe state machine in a single reusable hook used by both `/bar` and Owner Console.

**Contract**:
- `client.ts`: add `active_call_at: string | null` to `LampDTO`; add DTOs (`BarSessionDTO`, `BarPairingCodeDTO`, `QueueCallDTO`, `BarQueueDTO`, `BarPairResponseDTO`) and functions (`postCreateBarCode`, `fetchBarSessions`, `deleteBarSession`, `deleteAllBarSessions`, `postBarPair`, `fetchBarQueue`).
- `useVenueStream({ streamUrl, probeUrl, enabled, onUnauthorized })`:
  - Explicit `EventSource` lifecycle matching `architecture.md` §7 and F-02 `page.html`: on any `onerror`, close and recreate with jittered backoff (`0.5s` doubling to `4s` cap); `5s` connect timeout (handles Fly holding `CONNECTING`); `45s` silent-stall watchdog based on wall-clock time since last `queue` or `ping` event; immediate reconnect on `visibilitychange` (visible) and `online`.
  - After consecutive failures (e.g., `>= 2` failed attempts) or immediate close after a live session, probes `probeUrl` (`GET /api/v1/bar/queue` or `GET /api/v1/auth/me`) to distinguish `401` (invoke `onUnauthorized`) from `5xx`/network errors (remain in `Reconnecting…`).
  - Tracks `serverOffsetMs = Date.parse(server_time) - Date.now()` on every `queue` and `ping` event so wait timers stay clock-skew-safe without polling.
  - Exposes `{ status: "connecting" | "live" | "reconnecting", snapshot, serverOffsetMs }`.
- `useVenueStream.test.ts`: Vitest fake-timer tests verifying initial `queue` delivery, `502`/error backoff recovery, `5s` connect timeout retry, `45s` silent-stall watchdog reconnect, `visibilitychange`/`online` immediate reconnect, and `401` probe triggering `onUnauthorized` (while `503`/network error keeps `reconnecting`).

#### 2. Bar Tablet Pairing (`/bar/pair#CODE`) & Live Queue Screen (`/bar`)

**File**: `web/src/bar/BarPairPage.tsx`, `web/src/bar/BarScreenPage.tsx`, `web/src/bar/waitTime.ts`, `web/src/bar/useWakeLock.ts`, `web/src/App.tsx`

**Intent**: Replace the static `/bar` placeholder with the live Warm Dark FIFO queue screen and add the `GET`-safe `/bar/pair#CODE` confirmation flow, keeping both routes strictly outside `AuthProvider`.

**Contract**:
- `waitTime.ts`: `elapsedSeconds(calledAtIso, nowMs, serverOffsetMs)` clamps negative values to `0`; `formatWaitTime(secs)` outputs `MM:SS` for `< 3600s` (`00:00`–`59:59`) and `H:MM:SS` for `>= 3600s`; `isEscalated(secs, thresholdSecs)` returns `secs >= thresholdSecs` (inclusive).
- `useWakeLock.ts`: requests `navigator.wakeLock.request("screen")` when active and re-acquires on `visibilitychange` (visible); silently no-ops when unsupported or rejected.
- `BarPairPage.tsx` (route `/bar/pair`, outside `AuthProvider`): reads `#CODE` via `parsePairingFragment`, immediately strips the fragment from the URL via `window.history.replaceState` / router `replace`, displays the normalized `XXXX-XXXX` code and an explicit **Confirm & Connect Bar Screen** button (`GET` never calls `POST`). On submit, calls `POST /api/v1/bar/pair`, maps `400`/`404`/`429` to localized errors, and navigates to `/bar` on `200`.
- `BarScreenPage.tsx` (route `/bar`, replaces `BarPairingPage`, outside `AuthProvider`):
  - On mount, probes `GET /api/v1/bar/queue`:
    - `401` → renders the unpaired Bar Setup view (Warm Dark, step instructions, **manual 8-char code input form** calling `POST /api/v1/bar/pair`, and link to `/login`).
    - `5xx`/network → renders a truthful server-error + Retry card (never falsely claims unpaired).
    - `200` → activates `useVenueStream` (`/api/v1/bar/stream`) + `useWakeLock` and renders the live FIFO queue:
      - Header (`TopBar`): venue name, `Bar Screen` badge, `Live` (sage) / `Reconnecting…` (amber) pill, active waiting count, EN/PL + Theme toggle. No Disconnect button.
      - Empty state: centered `"All clear — no tables waiting"` (`design.md` §4.4).
      - Active FIFO list: strictly ordered as received from server (`#1`, `#2`, …); `#1` row promoted (`28–32px` bold table name & tabular monospace timer, elevated surface, warm amber `#1` badge, `Next up` pill); `#2+` rows (`20–24px` bold); optional description beneath name; 1 s tick interval recalculating elapsed time from `serverOffsetMs`; crossing `>= escalation_threshold_seconds` flips left accent bar, coral surface tint, coral border, coral timer, and explicit **`Urgent`** badge with pulsing dot (`design.md` §3, §4.4). No `✓ Handled` button (deferred to S-04).
      - On `onUnauthorized` (session revoked while live): transitions immediately to the unpaired Bar Setup view with a localized notice that the bar session was disconnected.

#### 3. Owner Console Tabs (`Paired Lamps` Live Status + `Bar Tablet Access`)

**File**: `web/src/pages/AppPage.tsx`, `web/src/lamps/LampsSection.tsx`, `web/src/bar-access/BarAccessSection.tsx`, `web/src/i18n/messages.ts`

**Intent**: Upgrade Owner Console (`/app`) into a clean two-tab layout (`Paired Lamps` and `Bar Tablet Access` — no simulator tab) with live `Idle`/`Calling now` lamp badges and complete bar-tablet pairing & revocation controls.

**Contract**:
- `AppPage.tsx`: when `venue` exists, renders accessible tab navigation (`role="tablist"` / `role="tab"`) switching between **Paired Lamps** (default; also auto-selected when `pairIntent` arrives from `/pair#CODE`) and **Bar Tablet Access**. Subscribes to `useVenueStream` (`/api/v1/venue/stream`, probe `/api/v1/auth/me`, `onUnauthorized: refresh`) while `venue` is present, passing the live map of calling `lamp_id -> called_at` to `LampsSection`.
- `LampsSection.tsx`: merges live SSE active-call state with `GET /api/v1/lamps` (`active_call_at`) to render each paired lamp's status pill (`Idle` muted vs `Calling now` amber/coral with live wait indicator).
- `BarAccessSection.tsx`:
  - Form with optional `Label` input (`1..40` chars, e.g., `"Main Bar"`) + **Generate Pairing Link** button (`POST /api/v1/bar-access/codes`).
  - Displays the active one-time code (`XXXX-XXXX`, monospace), full link (`${window.location.origin}/bar/pair#XXXX-XXXX`), expiry note (`10 min`, replacing any prior unused code), **Copy Link**, and **Copy Code** buttons with confirmation feedback.
  - Active Bar Sessions list (`GET /api/v1/bar-access/sessions` with monotonic request-id guard): shows label (or fallback `"Bar Tablet"`), paired timestamp, last active timestamp, per-session **Revoke** button (`DELETE /api/v1/bar-access/sessions/{id}`), and **Revoke All** button (`DELETE /api/v1/bar-access/sessions`) with inline confirmation when `>= 1` session exists. Maps `401` to `onUnauthorized`.
- `messages.ts`: complete English and Polish strings for all new bar pairing, live queue, escalation, connection status, tab, live badge, and bar-access labels/errors (no internal slice names in user-facing copy).

#### 4. Frontend Tests

**File**: `web/src/App.test.tsx`, `web/src/bar/waitTime.test.ts`

**Intent**: Cover `/bar`, `/bar/pair#CODE`, live FIFO rendering, timer formatting/escalation, Owner Console tabs, live `Idle`/`Calling now` updates, and bar session revocation.

**Contract**:
- `waitTime.test.ts`: negative skew clamps to `00:00`, `59:59` → `1:00:00` transition, escalation strictly false at `299s` and true at `300s` (`>=`).
- `App.test.tsx`:
  - `/bar` never calls `/api/v1/auth/me`, defaults to dark theme, shows unpaired setup + manual code entry on `401`, shows error+retry on `503`.
  - `/bar/pair#CODE` does NOT POST on initial render, strips `#CODE` from URL, POSTs on Confirm click, and transitions to live queue.
  - Live `/bar` queue renders `#1` promoted + `#2+` in strict FIFO order, updates on SSE `queue` event, flips to coral + `Urgent` at `>= 300s`, shows `Reconnecting…`, and returns to unpaired screen on revocation (`401`).
  - Owner Console renders 2 tabs (`Paired Lamps`, `Bar Tablet Access`), flips lamp badge from `Idle` to `Calling now` when `/api/v1/venue/stream` emits a call, generates/copies bar pairing link, and revokes single/all sessions.

### Success Criteria:

#### Automated Verification:

- TypeScript typecheck passes: `make web-typecheck`
- Frontend Vitest suite passes: `make web-test`
- Full production bundle + Go build pass: `make build`
- Full Go suite (including SPA tests) passes: `make test`

#### Manual Verification:

- Open `/app` in one window (Warm Light) and `/bar` in a separate window/private profile (Warm Dark); pair the bar tablet via `/bar/pair#CODE` and via manual code; verify live `Idle` → `Calling now` on `/app` and `#1 Next up` / `#2+` + `Urgent` escalation (with `ESCALATION_THRESHOLD_SECONDS=10` locally) on `/bar`; revoke the bar session from `/app` and confirm `/bar` disconnects immediately.

**Implementation Note**: After completing this phase and all automated verification passes, pause here for manual confirmation before proceeding to Phase 5.

---

## Phase 5: Standalone Lamp Simulator (`cmd/lampsim/`), Docs Sync, and Real-Tablet Verification

### Overview

Build the standalone local Lamp Simulator (`cmd/lampsim/`, `make sim`) completely separate from the production Faro binary and Docker image, sync all project documentation (`AGENTS.md`, `CLAUDE.md`, `docs/runbook.md`, `.env.example`, `architecture.md`, `design.md`), and execute full automated checks plus real-device tablet verification on Android Chrome and physical iPadOS Safari.

### Changes Required:

#### 1. Standalone Local Lamp Simulator

**File**: `cmd/lampsim/main.go`, `cmd/lampsim/server.go`, `cmd/lampsim/server_test.go`, `cmd/lampsim/index.html`, `Makefile`

**Intent**: Provide a realistic, standalone "virtual lamp bench" outside the production Faro binary that speaks the exact `POST /api/v1/device/call` contract via a local HTTP proxy (requiring zero CORS changes on production Faro).

**Contract**:
- CLI flags / env: `--addr` (default `127.0.0.1:5179`, loopback-only by default), `--target` / `FARO_TARGET` (default `http://127.0.0.1:8080`, validated as a bare `http://` or `https://` origin with no path/query/userinfo to prevent SSRF).
- Local routes:
  - `GET /`: serves embedded Warm Lighthouse HTML/CSS/JS UI (`//go:embed index.html`) displaying the configured target origin.
  - `POST /sim/call`: accepts `{"device_secret":"...","pressed_ms_ago":0}`, forwards `POST <target>/api/v1/device/call` with `Authorization: Bearer <device_secret>` and `Content-Type: application/json` (`{}` or `{"pressed_ms_ago":N}`), measures round-trip `latency_ms`, and returns `{"status":<code>,"latency_ms":<ms>,"retry_after":"...","body":"..."}` (never logging secrets).
- Embedded UI capabilities:
  - **Add lamps**: paste full multi-lamp output from `faro lamp create` (parses `code:` + `secret:` blocks into N virtual lamps at once), add a single lamp (`code` + `secret` + optional local nickname), or click **Add Unknown Lamp** (generates a random 32-byte base64url secret to test `401 Unauthorized`).
  - **Virtual lamp cards**: each card displays its sticker (`XXXX-XXXX` code, Copy button, clickable `<target>/pair#XXXX-XXXX` link opening Owner Console pairing in a new tab), optional `pressed_ms_ago` (0–30000 ms) input, tactile **Press Lamp** button, **Burst x5** button (for testing deduplication & rate-limiting), and live last-response badge + compact per-lamp event log (`202 Accepted · 42 ms`, `403 Forbidden (unpaired)`, `401 Unauthorized`, `429 Too Many Requests`).
  - Persists the user's virtual test bench in the simulator's own `localhost:5179` `localStorage` (completely isolated from Faro's origin) with Remove / Clear All controls.
- `Makefile`: add `sim` target (`FARO_TARGET ?= http://127.0.0.1:8080`, `SIM_ADDR ?= 127.0.0.1:5179`, `go run ./cmd/lampsim --addr $(SIM_ADDR) --target $(FARO_TARGET)`). Confirm `Dockerfile` still builds only `./cmd/server` so `cmd/lampsim` never enters the runtime image.
- `server_test.go`: unit/HTTP tests verifying target origin validation, proxy header/body forwarding (`Authorization: Bearer`, `pressed_ms_ago`), status/Retry-After passthrough (`202`/`401`/`403`/`429`), and `faro lamp create` block parsing logic.

#### 2. Repository & Foundation Docs Sync

**File**: `AGENTS.md`, `CLAUDE.md`, `docs/runbook.md`, `.env.example`, `context/foundation/architecture.md`, `context/foundation/design.md`

**Intent**: Remove all stale `sseprobe`/`SSE_PROBE_TOKEN` documentation and update canonical docs to reflect S-03's delivered endpoints, `ESCALATION_THRESHOLD_SECONDS`, two-tab Owner Console, and standalone `cmd/lampsim/` (`make sim`).

**Contract**:
- `AGENTS.md` & `CLAUDE.md`: update header summary with S-03, remove `internal/sseprobe/` entry, add `internal/barauth/`, `internal/queue/`, `internal/realtime/`, `internal/device/`, `cmd/lampsim/`, and `make sim` / `ESCALATION_THRESHOLD_SECONDS`.
- `docs/runbook.md`: remove `## SSE probe (temporary, removed in S-03)` section; document `ESCALATION_THRESHOLD_SECONDS` (default `300`, keep default in production) and using `make sim FARO_TARGET=https://parszykm-faro.fly.dev` for end-to-end verification.
  - Document a venue-scoped SQL reset for test calls, needed because each lamp can create only one call until S-04 adds dismissal. Run it as `app_migrator`, in one transaction: `ALTER TABLE public.active_calls NO FORCE ROW LEVEL SECURITY;` → `DELETE FROM public.active_calls WHERE venue_id = '<test venue id>';` → `ALTER TABLE public.active_calls FORCE ROW LEVEL SECURITY;`. Without `NO FORCE`, the `DELETE` silently affects 0 rows (`migrations/00002_venues.sql`). State that it briefly locks the table, is for dedicated test venues only, and does not signal the hub, so open `/bar` and `/app` pages must be reloaded.
- `.env.example`: remove `SSE_PROBE_TOKEN`; document optional `ESCALATION_THRESHOLD_SECONDS=300`.
- `context/foundation/architecture.md` & `context/foundation/design.md`: edit in place to reflect the standalone `cmd/lampsim/` simulator (`make sim`) and Owner Console having `Paired Lamps` + `Bar Tablet Access` tabs (no embedded simulator tab) and 5-minute default escalation threshold.

#### 3. Verification Record for Real Tablets

**File**: `context/changes/live-fifo-bar-queue/tablet-verification.md`

**Intent**: Record the measured real-device recovery results on Android Chrome (deferred from F-02) and physical iPadOS Safari against the deployed `/bar` screen on Fly.io (`parszykm-faro.fly.dev`), plus end-to-end `make sim` latency and NAT verification.

**Contract**:
- Capture pass/fail measurements for: 10-minute quiet period, sleep/wake recovery (`<= 10 s`), Wi-Fi drop/restore (`<= 10 s`), live Fly rolling deploy recovery (`<= 10 s` after `/healthz`), press-to-screen live visibility via `make sim`, FIFO ordering + deduplication, `403` unpaired & `401` unknown rejection, and session revocation closing the tablet stream immediately.
- Press-to-screen latency is recorded in two separate samples that are never merged:
  - **Warm:** at least 40 new calls (e.g. 10 paired lamps × 4 rounds, clearing the test venue between rounds with the runbook SQL), with p95 `< 2 s`.
  - **Cold:** at least 5 new calls, each after more than 5 minutes without database activity. Record the values as a known limit, with no pass/fail threshold.
- Record the always-warm database decision as an open item that must be closed before the first real venue goes live.

### Success Criteria:

#### Automated Verification:

- Frontend checks and production build pass: `make web-typecheck && make web-test && make web-build`
- Go formatting, vet, and full race test suite pass (including `cmd/lampsim`): `make lint && make test`
- Managed Postgres isolation/catalog verification passes: `make test-managed`
- Runtime container image builds cleanly without `cmd/lampsim` or `sseprobe`: `make image`
- Vulnerability scan passes: `make vuln`

#### Manual Verification:

- Run `make sim` locally against local `bin/faro serve`: paste `faro lamp create --count 3` output, press an unpaired lamp (`403`), click its `/pair#CODE` link to pair in Owner Console, press paired lamps (`202`), verify live `< 2 s` FIFO ordering, deduplication, `pressed_ms_ago` backdating, `Calling now` badge on `/app`, `Urgent` escalation, and unknown lamp `401`.
- After deploying to Fly.io (`parszykm-faro.fly.dev`), run `make sim FARO_TARGET=https://parszykm-faro.fly.dev` and complete `tablet-verification.md` on real Android Chrome and physical iPadOS Safari (quiet period, sleep/wake, Wi-Fi drop, rolling deploy, revocation, warm `< 2 s` p95 press-to-screen latency, and separately recorded cold-start latency).

---

## Testing Strategy

### Unit Tests:
- `internal/barauth`: code normalization/hashing, label normalization (including invisible chars / emoji ZWJ), token format validation.
- `internal/realtime`: `Hub` coalescing under bursts, venue isolation, per-venue (`20`) and global (`200`) limits, idempotent unsubscribe, single and batch session revocation.
- `internal/device`: two-tier rate limiter (per-lamp burst 10 / refill 1 per 2 s; per-IP failed-auth burst 15 / refill 1 per 4 s; validated-secret LRU without time expiry bypassing IP block for paired lamps behind NAT; bounded LRU eviction; malformed/overlong Authorization header rejection before LRU).
- `cmd/lampsim`: target origin validation, `POST /sim/call` proxy forwarding, status/Retry-After passthrough.
- `web/src/bar/waitTime.test.ts` & `web/src/realtime/useVenueStream.test.ts`: `MM:SS` / `H:MM:SS` formatting, negative skew clamping, `>= 300s` boundary, `502` backoff reconnect, `5s` connect timeout, `45s` silent-stall watchdog, `visibilitychange`/`online`, `401` vs `503` probe handling.

### Integration Tests (PostgreSQL via `dbtest.New`):
- `internal/db/queue_bar_test.go`: fail-closed RLS on `active_calls`, `bar_pairing_codes`, `bar_sessions`; column-level exclusion of `device_secret_hash` and `token_hash`; composite FK rejecting cross-venue/unpaired inserts; concurrent deduplication; atomic single-use bar code exchange; `CatalogViolations` and `TestMigrate_RoundTrip`.
- `internal/queue/service_test.go`: FIFO order, `pressed_ms_ago` clamping/backdating, concurrent duplicate clicks, late-retry guard against `dismissed_at`, cross-venue isolation.
- `internal/httpapi/bar_queue_api_test.go`: full HTTP + TCP SSE round trips for `/api/v1/device/call`, `/api/v1/bar/pair`, `/api/v1/bar/queue`, `/api/v1/bar/stream`, `/api/v1/bar-access/...`, `/api/v1/venue/stream`, NAT multi-lamp immunity under bad-secret spam, revocation closing live SSE streams, and graceful shutdown (`stopping`) closing open SSE streams.
- `web/src/App.test.tsx`: `/bar`, `/bar/pair#CODE`, `/app` tabs, live `Idle`/`Calling now` flip, escalation rendering, and revocation transition.

### Manual Testing Steps:
1. Run `faro lamp create --count 3`, start `make sim`, paste the output, press an unpaired lamp (`403`), and press an unknown lamp (`401`) — verify neither appears on `/bar`.
2. Click `/pair#CODE` stickers from `make sim` to pair two lamps in Owner Console (`/app`), pair a bar tablet via `/bar/pair#CODE` and via manual code on `/bar`, press both lamps (including a repeat click and a backdated `pressed_ms_ago=15000`), and verify strict FIFO ordering, deduplication, `Idle` → `Calling now` on `/app`, and `Urgent` escalation at threshold.
3. Revoke the bar session from Owner Console and verify `/bar` disconnects immediately to the unpaired setup screen.
4. Verify live recovery on real Android Chrome and physical iPadOS Safari against Fly.io and record measurements in `context/changes/live-fifo-bar-queue/tablet-verification.md`.

## Performance Considerations

- **Neon Free scale-to-zero preserved:** SSE heartbeats (`ping` every 15 s) run purely in Go memory and never query PostgreSQL; no periodic DB polling or cleanup cron is introduced.
- **256 MB Fly Machine memory bounds:** All rate-limiter and validated-secret LRUs are strictly bounded (`4096` entries max, fixed-size hashed keys); SSE connections are capped at `20/venue` and `200` global; `EventBroker` signals coalesce in a 1-element buffer so stalled clients never accumulate memory or block publishers.
- **Low-latency hot path (`< 2 s` p95 while Neon is awake):** Indexed lookup on `lamps.device_secret_hash` (UNIQUE) + single `WithVenue` `INSERT ... ON CONFLICT DO NOTHING` + in-memory channel signal + single indexed FIFO `SELECT` on `(venue_id, called_at, created_at, id) WHERE dismissed_at IS NULL`.
- **Cold start (known limit):** SSE pings never touch the database, so after about 5 quiet minutes the next call waits for Neon to wake (about 4.7 s measured). This wake-up is also close to the client's 5 s connect timeout, so a reconnect on a cold database may need a second attempt. Phase 5 measures warm and cold calls separately.

## Migration Notes

- `migrations/00006_live_queue_and_bar_access.sql` is strictly additive (expand-only): it adds a new unique constraint on `lamps (id, venue_id)` (non-conflicting since `id` is already PK), a new column grant for `app_definer`, three new tables, and four new `app_sys` functions. The previous S-02 binary continues working uninterrupted during the rolling deploy between `faro migrate` and `flyctl deploy`.
- Removing `SSE_PROBE_TOKEN` from `cmd/server/config.go` is safe even if the Fly secret is still set (unused env vars are ignored); unset `SSE_PROBE_TOKEN` on Fly via `fly secrets unset SSE_PROBE_TOKEN` during deploy verification if previously configured.

## References

- Roadmap slice: `context/foundation/roadmap.md` (`S-03`)
- Architecture & contracts: `context/foundation/architecture.md` (§3–§8)
- Product requirements: `context/foundation/prd.md` (`US-01`, `FR-007`–`FR-009`, NFRs, Access Control)
- Design tokens & screens: `context/foundation/design.md` (§2–§4)
- Proven F-02 SSE verification & deferred tablet checks: `context/archive/2026-12-22-deploy-health-baseline/tablet-verification.md`
- Existing RLS & lamp schema pattern: `migrations/00004_owners_and_sessions.sql`, `migrations/00005_lamps.sql`
- Existing SSE server/client reference (to be replaced & removed): `internal/sseprobe/probe.go`, `internal/sseprobe/page.html`

## Progress

> Convention: `- [ ]` pending, `- [x]` done. Append ` — <commit sha>` when a step lands. Do not rename step titles. See `references/progress-format.md`.

### Phase 1: Database Schema, RLS, and `app_sys` Functions

#### Automated

- [x] 1.1 Migration applies cleanly to local dev DB (`make migrate`) — 3a85d49
- [x] 1.2 Catalog drift, round-trip migration, and new DB isolation tests pass with race detector (`make test`) — 3a85d49
- [x] 1.3 Managed non-superuser Postgres verification passes (`make test-managed`) — 3a85d49
- [x] 1.4 Go formatting and vet pass (`make lint`) — 3a85d49

#### Manual

- [x] 1.5 Review `migrations/00006_live_queue_and_bar_access.sql` for RLS, secret exclusion, and backward compatibility — 3a85d49

### Phase 2: Backend Domain Services (`barauth`, `queue`, `realtime`, `device`)

#### Automated

- [x] 2.1 All unit and PostgreSQL integration tests pass with `-race` (`make test`) — 1c82737
- [x] 2.2 Short unit tests pass without DB (`make test-short`) — 1c82737
- [x] 2.3 Formatting and vet pass (`make lint`) — 1c82737

#### Manual

- [x] 2.4 Review `internal/queue/service.go` and `internal/device/ratelimit.go` for post-commit publish and secret-free logging — 1c82737

### Phase 3: HTTP API, SSE Streams, and `internal/sseprobe` Removal

#### Automated

- [x] 3.1 Full Go suite passes with `-race` (`make test`) — 0e57035
- [x] 3.2 Managed Postgres verification passes (`make test-managed`) — 0e57035
- [x] 3.3 Lint and vet pass (`make lint`) — 0e57035
- [x] 3.4 No leftover `sseprobe` or `SSE_PROBE_TOKEN` references in Go code — 0e57035

#### Manual

- [x] 3.5 Verify live `/api/v1/bar/stream` (`event: queue` + 15 s `ping`) via local `bin/faro serve` and `curl` — 0e57035

### Phase 4: Frontend — Bar Tablet Screen (`/bar`, `/bar/pair`) and Owner Console Tabs

#### Automated

- [x] 4.1 TypeScript typecheck passes (`make web-typecheck`) — 557ebda
- [x] 4.2 Frontend Vitest suite passes (`make web-test`) — 557ebda
- [x] 4.3 Full production bundle and Go build pass (`make build`) — 557ebda
- [x] 4.4 Full Go suite passes (`make test`) — 557ebda

#### Manual

- [x] 4.5 End-to-end local check of `/app` tabs, `/bar/pair#CODE` + manual code, live FIFO/escalation, and instant session revocation — 557ebda

### Phase 5: Standalone Lamp Simulator (`cmd/lampsim/`), Docs Sync, and Real-Tablet Verification

#### Automated

- [x] 5.1 Frontend checks and production build pass (`make web-typecheck && make web-test && make web-build`) — 0dae5a0
- [x] 5.2 Go formatting, vet, and full race test suite pass including `cmd/lampsim` (`make lint && make test`) — 0dae5a0
- [x] 5.3 Managed Postgres isolation/catalog verification passes (`make test-managed`) — 0dae5a0
- [x] 5.4 Runtime container image builds cleanly without `cmd/lampsim` or `sseprobe` (`make image`) — 0dae5a0
- [x] 5.5 Vulnerability scan passes (`make vuln`) — 0dae5a0

#### Manual

- [x] 5.6 End-to-end local verification using `make sim` (`403` unpaired, `/pair#CODE`, `202` paired, FIFO/dedup/`pressed_ms_ago`, `401` unknown) — 0dae5a0
- [ ] 5.7 Real-tablet verification on Android Chrome and physical iPadOS Safari against Fly.io recorded in `tablet-verification.md`
