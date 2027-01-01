---
project: "Faro"
status: draft
created: 2026-12-15
updated: 2026-12-30
aligned_with:
  - context/foundation/prd.md
  - context/foundation/tech-stack.md
---

# Solution Architecture — Faro

## 1. Architectural Overview

Faro is designed as a **single-repository, single-binary Go backend** paired with an embedded **React + TypeScript** web frontend, backed by **PostgreSQL** and deployed as a Docker container to **Fly.io** (with a direct, zero-rewrite portability path to self-hosted VPS/Docker at scale).

```mermaid
flowchart LR
    Lamp["Simulated Lamp / Future ESP32-C3-MINI-1"] -->|"HTTPS POST /api/v1/device/call<br/>(Bearer device_secret)"| GoAPI["Go Backend (Single Binary on Fly.io)<br/>net/http + Rate Limiter + go:embed SPA"]
    Owner["Restaurant Owner (Browser)"] -->|"HTTPS (Owner Session Cookie)"| GoAPI
    Bar["Bar Tablet (iPadOS Safari / Android Chrome)"] -->|"HTTPS SSE /api/v1/bar/stream + POST Dismiss/Undo<br/>(Bar Session Cookie)"| GoAPI
    GoAPI -->|"pgxpool WithVenue Tx<br/>(PostgreSQL RLS Fail-Closed)"| PG[("PostgreSQL")]
    GoAPI <-->|"EventBroker Interface<br/>(MVP: In-Memory Go Hub -> 2+ instances: Postgres LISTEN/NOTIFY)"| GoAPI
```

### Design Principles
- **Simple MVP, clean scale seam:** Minimize moving parts for the 3-week after-hours MVP (Go binary + PostgreSQL only), while placing explicit interfaces (`EventBroker`, transport-decoupled `QueueService`) at every horizontal scaling boundary.
- **Defense-in-depth tenant isolation:** Enforce venue isolation both in Go service/middleware boundaries and in PostgreSQL via fail-closed Row Level Security (RLS).
- **Hardware-ready external contract:** The simulated lamp invokes the exact same stateless HTTPS device contract planned for battery-powered `ESP32-C3-MINI-1` lamps.

---

## 2. Repository & Runtime Topology

A single repository produces one deployable Docker image containing the compiled Go server with the built frontend embedded via `go:embed`.

```text
faro/
├── cmd/server/          # Application entrypoint (serve, migrate), config, graceful shutdown
├── cmd/dbsetup/         # Managed-Postgres role, password and database setup (not in the runtime image)
├── cmd/lampsim/         # Standalone local lamp simulator, `make sim` (not in the runtime image)
├── internal/
│   ├── auth/            # Owner auth, sessions, login and pairing rate limiters
│   ├── barauth/         # One-time bar pairing codes, revocable bar-tablet sessions
│   ├── venue/           # Venue lifecycle (1 venue per owner in MVP)
│   ├── lamp/            # Lamp pairing, editing, unpairing, device identity lookup
│   ├── queue/           # Strict FIFO queue, deduplication, fixed escalation, dismiss/undo
│   ├── device/          # Rate limits for device calls
│   ├── realtime/        # EventBroker interface, in-memory hub (MVP)
│   ├── db/              # VenueID, pgxpool setup, WithVenue RLS tx helper, migration runner
│   ├── dbtest/          # Integration harness: fresh migrated DB per test, catalog drift guard
│   └── httpapi/         # Router, health checks, middleware, owner/bar/device API, SSE handler, SPA static handler
├── web/                 # Vite + React + TypeScript + Tailwind SPA
│   └── src/             # Owner Console, Bar Queue Screen
├── migrations/          # Go package embedding goose SQL migrations (schema + RLS policies)
│   └── bootstrap/       # roles.sql: cluster-level role bootstrap, applied outside goose
├── docs/runbook.md      # Setup, deploy, rollback and recovery procedures
├── Dockerfile           # Multi-stage build: Node (web/dist) -> Go binary -> minimal runtime image
└── docker-compose.yml   # Local PostgreSQL for development & integration tests
```

- **Development workflow:** Go backend serves `/api/...`; Vite dev server proxies `/api` to Go with hot module reload.
- **Production workflow:** Single multi-stage `Dockerfile` builds `web/dist`, embeds it into the Go binary via `go:embed`, and ships one container to Fly.io via GitHub Actions (`auto-deploy-on-merge`). No separate CORS configuration or dual-host routing is needed.

---

## 3. Data Model & Multi-Tenant Isolation (PostgreSQL + RLS)

### Isolation Strategy: Shared Database + Fail-Closed PostgreSQL RLS
Per-venue databases or schemas are explicitly rejected as operational overkill for up to 10,000 small venues. Instead, Faro uses a **shared PostgreSQL database** with **defense-in-depth Row Level Security**:

1. **Three database roles** (none is `SUPERUSER`, `BYPASSRLS` or `CREATEROLE`; bootstrapped idempotently by `migrations/bootstrap/roles.sql`):

   | Role | Login | Purpose |
   | :--- | :--- | :--- |
   | `app_migrator` | yes | Runs goose migrations and owns schema objects. Member of `app_definer`, so it can hand function ownership to it. |
   | `app_user` | yes | Runtime role used by the Go application. Subject to forced RLS. Never a member of the other two roles. |
   | `app_definer` | no | Owns schema `app_sys` and the approved `SECURITY DEFINER` functions. Least privilege per table: one explicit grant plus one role-scoped policy per operation a function needs (`SELECT` on `venues` in F-01; targeted `UPDATE`/`DELETE` added by the slices that need them, e.g. lamp pairing in S-02 and Undo cleanup in S-04). Unreachable from `app_user`. |
2. **Mandatory RLS on tenant tables:** Every venue-scoped table carries `venue_id UUID NOT NULL` (indexed as the leading key, e.g., `(venue_id, ...)`), with both `ENABLE ROW LEVEL SECURITY` and `FORCE ROW LEVEL SECURITY`.
   - **Exception, `lamps`:** `venue_id` is nullable because an unpaired lamp belongs to no venue. RLS is still enabled and forced, and `app_user` receives **column-level `SELECT`** on `(id, pairing_code, venue_id, name, description, paired_at)` only (never `device_secret_hash`, and no direct `INSERT`/`UPDATE`/`DELETE`), so `app_user` cannot see unpaired lamps and cannot mutate `lamps` directly.
   - **Registration, pairing, and unpairing** therefore go through narrow `SECURITY DEFINER` functions in schema `app_sys` owned by `app_definer` (with least-privilege column grants). `app_sys.register_lamp` is executable by `app_migrator` only. `app_sys.pair_lamp` is called inside `WithVenue`, derives the venue from `app_current_venue_id()` (granted to `app_definer` in `00005`), locks the row with `FOR UPDATE`, and claims only a lamp whose `venue_id IS NULL`. A unique index on `(venue_id, lower(name COLLATE pg_catalog.pg_c_utf8))` rejects case-insensitive duplicate table names within the same venue (including Polish characters) while allowing identical names across venues. Unpairing (S-05) releases only a lamp owned by the current venue.
3. **Fail-closed policy:** Policies compare `venue_id = app_current_venue_id()`. That function is the single definition of `NULLIF(current_setting('app.current_venue_id', true), '')::uuid`; it has a SQL-standard body without a `SET` clause, so the planner inlines it into policy predicates. If application code ever omits the venue context, PostgreSQL returns zero rows and rejects writes rather than leaking cross-tenant data; a malformed value raises a cast error. Policies always name a role (`TO app_user`, `TO app_definer`), never `PUBLIC`.
4. **Transaction-scoped context (`pgxpool`):** Because connection pools reuse connections across requests, session-level `SET` is forbidden. All tenant-scoped queries run inside `(*db.DB).WithVenue(ctx, venueID, fn)`, which begins a transaction and executes `SELECT set_config('app.current_venue_id', $1, true)` (transaction-local) before `fn`. `db.VenueID` cannot be zero: a zero id returns `db.ErrNoVenue` before any connection is acquired. The pool is not exported.
   - **System path:** lookups that must run before a venue is known call `SECURITY DEFINER` functions in schema `app_sys` from `(*db.DB).WithoutVenue`. Each function is owned by `app_definer`, pins `search_path = pg_catalog, pg_temp` (so `pg_temp` cannot shadow tables) with every object schema-qualified, revokes `EXECUTE` from `PUBLIC`, grants it to `app_user` only, and returns minimal identifiers. That list of functions is the whole reviewable bypass surface.
5. **Cross-tenant test guardrail:** Automated integration tests (`internal/dbtest` harness, fresh migrated database per test) assert that Venue A sessions cannot read, modify, dismiss, or receive events for Venue B's lamps or calls, and that unpaired lamps are rejected. A catalog drift test fails CI if any table in a non-system schema lacks enabled + forced RLS and role-scoped policies, if a policy targets `PUBLIC` or an `app_user` policy does not reference `app_current_venue_id()`, if a view is not `security_invoker` or a materialized view is readable by `app_user` (owner-rights objects bypass RLS, and `app_migrator` inherits `app_definer`'s read policies), if role attributes or `app_user` memberships drift, or if a `SECURITY DEFINER` function breaks the system-path rules. The server also refuses to start as a role that could bypass RLS.

### Conceptual Entities (Schema Pinned in Per-Slice Plans)
- `owners` — Owner account credentials / login identity.
- `owner_sessions` — Revocable owner sessions (opaque random token stored hashed via SHA-256, with expiry).
- `venues` — Isolated restaurant venue (`owner_id` unique in MVP → 1 venue per owner).
- `bar_pairing_codes` — At most one unused bar pairing code per venue, stored hashed via SHA-256, with expiry.
- `bar_sessions` — Revocable venue-scoped sessions for standalone bar tablets (token stored hashed via SHA-256).
- `lamps` — Device registry with unguessable 8-character Crockford base32 factory `pairing_code` (40 bits, displayed `XXXX-XXXX`, travelling in the `/pair#XXXX-XXXX` URL fragment so it never reaches server logs) and `device_secret_hash` (SHA-256 over the decoded 32-byte raw secret), nullable `venue_id` (enforcing at most one venue per lamp), unique-per-venue table `name` (1–40 chars, with invisible format characters removed so two names that look the same cannot coexist), and optional `description` (up to 200 chars). `POST /api/v1/lamps/pair` enforces a per-owner failed-attempt token bucket (burst 10, refill 1 per 30 s, reserve-before-lookup with refund on everything except unknown codes and lamps paired elsewhere).
- `active_calls` — Active queue per `venue_id` with `lamp_id`, `called_at`, and nullable `dismissed_at` (for the brief Undo window). A composite foreign key `(lamp_id, venue_id)` → `lamps (id, venue_id)` (backed by a unique constraint on `lamps`) guarantees that a call can only exist in the venue the lamp is currently paired to.

Lookups that run before a venue is known (owner login and session, bar session, device secret) use the same approved `app_sys` function path.

---

## 4. Core Domain Mechanics

### Strict FIFO & Atomic Deduplication
- A partial unique index on `active_calls (lamp_id) WHERE dismissed_at IS NULL` enforces deduplication atomically inside PostgreSQL.
- An incoming call executes `INSERT INTO active_calls (...) VALUES (...) ON CONFLICT (lamp_id) WHERE dismissed_at IS NULL DO NOTHING`. The conflict target is always named so that unrelated constraint violations are not silently swallowed:
  - First click creates the active entry with a server-computed `called_at` (receipt time minus the bounded `pressed_ms_ago`, see §6) and signals a queue change.
  - Repeated clicks while waiting leave the original `called_at` and FIFO position untouched and do not emit redundant queue updates.
- Queue ordering is strictly `ORDER BY called_at ASC, created_at ASC, id ASC`.
- **Signal after commit:** every mutation signals the `EventBroker` only after its transaction commits, so subscribers never read a state that is not yet visible or was rolled back.

### Fixed Escalation Threshold
- MVP uses a fixed wait-time threshold of 5 minutes, overridable with `ESCALATION_THRESHOLD_SECONDS` and sent to the bar screen in the queue payload.
- Both backend and bar UI calculate elapsed time from `called_at` against server-synced timestamps so visual escalation flips accurately without polling.

### Dismissal, Brief Undo, and Unpairing
- **Mark as handled:** Sets `dismissed_at = NOW()` on the active call and publishes an update removing it from the live bar view.
- **Undo window (5–10 seconds):** Clicking Undo within the window clears `dismissed_at`, restoring the exact original `called_at` and FIFO position.
- **Guest clicks during the Undo window:** The click creates a new active call. If staff then press Undo, the same transaction deletes the newer call and restores the original one, so the guest keeps the earlier position and the queue never shows the lamp twice. Without Undo, the new call simply stays in the queue.
- **Retention:** Dismissed rows are kept for at least 60 seconds (longer than the Undo window and the device retry limit in §6), then deleted. Cleanup runs opportunistically on each dismissal within the venue, plus an hourly sweep. No frequent background job: polling the database every few seconds would keep a scale-to-zero database awake around the clock. No long-term call history is retained in MVP.
- **Unpairing a lamp:** In one transaction, the `app_sys` function locks the lamp row (`FOR UPDATE`), deletes its calls, and sets `venue_id = NULL`; a queue change is signalled after commit. The lock is taken first so a concurrent click either commits before it and is deleted, or runs after it and fails the composite foreign key. That failure is returned as `403`, so no ghost item remains.

---

## 5. Authentication & Access Control

| Actor | Mechanism | Scope & Lifecycle |
| :--- | :--- | :--- |
| **Owner** | Email + password (Argon2id hash) → opaque session token in an `HttpOnly`, `Secure`, `SameSite=Lax` cookie, stored hashed in `owner_sessions`. No email provider in MVP: owner accounts are created manually by the operator, who also resets passwords; public sign-up and login links are deferred | Full management of their single Venue, lamps, and bar-tablet access |
| **Bar Screen / Waiter** | Owner generates a short-lived one-time **bar pairing link / code**; opening it on the bar tablet shows a confirm button whose `POST` exchanges it for a long-lived `HttpOnly` bar session cookie. The `GET` never consumes the code, so chat link previews cannot burn it | Strictly limited to viewing the live queue (`GET /api/v1/bar/...`) and marking/undoing calls (`POST`). No access to owner/venue/lamp settings. Owner can revoke all or individual bar sessions at any time; revoking also closes that session's open SSE stream |
| **Lamp (Simulated & Future ESP32)** | Factory unguessable `device_secret` sent via `Authorization: Bearer <device_secret>` (SHA-256 hashed in DB) | Can only invoke `POST /api/v1/device/call`. Server resolves `venue_id` solely from the paired lamp record; unknown lamps return `401`, unpaired lamps `403`, and neither touches any queue |

---

## 6. Device Ingestion Contract (ESP32-C3-MINI-1 Ready)

- **Endpoint:** `POST /api/v1/device/call` (HTTPS over port 443 for maximum compatibility with restaurant Wi-Fi firewalls).
- **Host:** a domain owned by the project, never the platform's `*.fly.dev` address. The host is baked into firmware, so it must survive a hosting change.
- **Headers:** `Authorization: Bearer <device_secret>`, `Content-Type: application/json`.
- **Request Body (MVP):** Empty or minimal JSON (`{}`), explicitly extensible for post-MVP telemetry (`battery_mv`, `rssi`, `fw_version`, `event_type`).
  - Optional `pressed_ms_ago` (integer, default `0`): time since the physical press, so FIFO follows press order rather than Wi-Fi connect order. The server clamps it to 0–30 000 ms, which bounds how far a faulty lamp can move itself forward.
- **Response:** Compact status (`202 Accepted` on valid paired lamp; `401` on unknown lamp, `403` on unpaired lamp; `429` on rate-limit).
- **Retries:** On a timeout, connection error, `429`, or `5xx`, the lamp retries with backoff for at most 30 s after the press, updating `pressed_ms_ago` each time. It does not retry `401`/`403`. Retries are safe: while the call is active they are deduplicated, and if the computed press time is earlier than the lamp's latest retained `dismissed_at`, the server returns `202` without creating a new call.
- **Battery lifecycle alignment (`≥ 7 days`):** Designed for stateless deep-sleep operation on `ESP32-C3-MINI-1` (wake on button press → Wi-Fi connect → single HTTPS POST → deep sleep). This covers only the radio; light output may dominate the energy budget.
- **Simulated lamps:** `faro lamp create` registers lamps and prints each `pairing_code` and `device_secret` once; only the secret's hash is stored. The standalone simulator (`cmd/lampsim/`, `make sim`) runs on the tester's computer, outside the production binary and image. It takes the pasted output, keeps the secrets in its own `localhost` browser storage, and calls the real endpoint through a local proxy, so Faro needs no CORS rules. The API never returns a device secret.
- **Open hardware questions (before firmware):** measured press-to-screen latency including Wi-Fi wake and TLS against the `< 2 s` p95 target, power draw including the light, trusted root certificates and their rotation, and an OTA update path.
- **Future extensibility:** `device` HTTP handlers delegate immediately to `queue.Service.RegisterCall(ctx, lampID)`. Adding future network adapters (e.g., MQTT or bidirectional device commands for wired/enhanced lamps) plugs into the same domain service without rewriting queue or isolation logic.

---

## 7. Realtime Bar Queue Delivery & Scaling Path

### Transport: Server-Sent Events (SSE)
- Endpoint: `GET /api/v1/bar/stream` served directly by Go `net/http` (`Content-Type: text/event-stream`).
- **Client reconnect is explicit, not assumed.** Native `EventSource` retries after network errors, but a non-200 response (e.g., a `502` during a deploy) closes it permanently. The bar client therefore:
  - recreates the stream with backoff and jitter (0.5 s doubling to a 4 s cap) whenever it closes;
  - gives up on a connection attempt after 5 s without a first event and starts a new one, because Fly can hold a request while no Machine is healthy and `EventSource` then stays in `CONNECTING` without an error;
  - runs a watchdog that reopens the stream after 45 s without any event;
  - reconnects on `visibilitychange` and `online`, i.e. after the tablet wakes;
  - checks `GET /api/v1/bar/queue` after repeated failures, because `EventSource` hides the status code: `401` shows the bar-pairing screen, anything else stays in `Reconnecting…`;
  - requests a screen Wake Lock where available.
- **Full state, no deltas:** State travels in a single event type, `queue`, always containing the full current active queue plus server time (for clock-skew-safe wait timers). It is sent on connect and after every change. Queues are short, so this costs little and removes lost-update and ordering bugs. The handler subscribes to the broker before reading the first snapshot, so no change falls in between.
- **Heartbeat:** a named `ping` event every 15 s. An SSE comment (`: ping`) would keep the proxy connection open but is invisible to JavaScript, so the watchdog could not use it.
- **Measured recovery (F-02, 2026-12-29):** verified through Fly Proxy on iPhone 12 (iOS 26.5.2 / Safari 26.5.2, WebKit proxy for iPadOS Safari): 10-min quiet period `600.06 s` (40 pings, max gap `15.11 s`, no buffering), sleep/wake `0.27 s` (after `130.22 s` sleep), real deploy `0.00 s` after `/healthz` (`1.32 s` total offline), forced `502` `2.03 s` (50 ms proxy passthrough), silent stall `44.79 s`. Android Chrome (and physical iPad hardware) verification is deferred to S-03 (`context/archive/2026-12-22-deploy-health-baseline/tablet-verification.md`).
- Dismiss and Undo actions use standard `POST` endpoints (`POST /api/v1/bar/calls/{id}/dismiss`, `POST /api/v1/bar/calls/{id}/undo`).

### Event Broker & Horizontal Scaling Seam
```go
type EventBroker interface {
    // Publish signals that the venue's queue changed. Call after commit.
    Publish(ctx context.Context, venue db.VenueID) error
    // Subscribe returns a coalescing signal (buffer of 1); readers re-read the queue.
    Subscribe(ctx context.Context, venue db.VenueID) (<-chan struct{}, func(), error)
}
```
- **MVP (Single Go Instance on Fly.io):** In-memory Go pub/sub hub (`map[venueID]set[chan]`) — zero extra infrastructure. Concurrent SSE capacity on the chosen Machine size must be measured before relying on it.
- **Scale Path (2+ Go Instances / HA):** Swap the `EventBroker` implementation to **PostgreSQL `LISTEN/NOTIFY`** with the venue ID as payload. It adds no new infrastructure but needs one direct (non-pooled) connection per instance, and must signal all local subscribers after that connection is re-established. Consider **NATS** only if measurements show `LISTEN/NOTIFY` is the bottleneck.

---

## 8. Noisy-Neighbor & Burst-Click Protection

To ensure one misbehaving or spammed venue cannot degrade service for others (100x scale guardrail):
- **Rate limiting that never drops valid calls:** Lamps in one restaurant usually share a public IP, so a tight per-IP limit would reject real guests.
  - The main limit is a per-lamp token bucket in RAM, keyed by the hash of the presented secret and checked before acquiring a PostgreSQL connection.
  - The per-IP limit counts only failed authentications. When it is exceeded, only secrets not recently validated are rejected.
  - The client IP comes from `Fly-Client-IP`, not the socket address, which belongs to the proxy.
  - Limiter state is a bounded LRU, so random secrets cannot exhaust memory.
- **Idempotent DB writes:** `ON CONFLICT DO NOTHING` prevents repeated clicks within allowed rate limits from triggering write amplification or broadcasting redundant SSE events.
- **Stalled SSE clients:** Signals coalesce in a one-element buffer, so publishing never blocks. Each stream write has a deadline; a client that misses it is disconnected and recovers through reconnect and a full `queue` event.

---

## 9. Deferred / Post-MVP Architecture Evolution

1. **Multi-instance HA & Auto-Scaling:** Use `LISTEN/NOTIFY` as `EventBroker` when moving from 1 to N Go instances. Per-instance rate limits are acceptable at first; add a shared store only if needed.
2. **Physical `ESP32-C3-MINI-1` Firmware & Provisioning:** Separate firmware repo/module speaking the locked `POST /api/v1/device/call` contract, plus captive-portal/BLE Wi-Fi provisioning.
3. **Richer Lamp Networking:** Optional MQTT bridge or downlink config endpoints for battery telemetry, LED feedback on dismissal, or OTA firmware updates.
4. **Multi-Venue per Owner & Analytics:** Relax the 1:1 `venues.owner_id` constraint and add an async call-history archive without changing the live `active_calls` hot path.
