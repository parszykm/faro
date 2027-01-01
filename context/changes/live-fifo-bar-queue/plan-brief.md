# Simulated Lamp Calls and Live FIFO Bar Queue (S-03) — Plan Brief

> Full plan: `context/changes/live-fifo-bar-queue/plan.md`

## What & Why

S-03 is Faro's North Star slice: it proves the complete multi-tenant table-call loop end-to-end. Simulated lamps invoke the exact stateless HTTPS contract planned for future `ESP32-C3-MINI-1` hardware (`POST /api/v1/device/call`), entering a strict-FIFO, deduplicated queue per venue that streams live (`< 2 s` p95) to a standalone Bar Tablet screen (`/bar`) with elapsed timers and visual urgency escalation.

## Starting Point

`F-01`, `F-02`, `S-01`, and `S-02` are live on Fly.io + Neon Postgres: fail-closed RLS, owner auth, single-venue onboarding, operator lamp registration (`faro lamp create`), and owner lamp pairing (`/pair#CODE`) are in place, alongside a temporary F-02 SSE probe (`internal/sseprobe`) and a static `/bar` placeholder.

## Desired End State

An owner pairs lamps in Owner Console (`/app`), generates a one-time bar-tablet pairing link/code for staff, and watches live `Idle`/`Calling now` status on `Paired Lamps`. Bar staff open `/bar` (Warm Dark) on a standalone tablet, see incoming calls in strict oldest-first FIFO order with live server-synced timers and coral-red `Urgent` escalation at `>= 5 min`, and automatically recover from drops, deploys, and sleep/wake. A separate local Lamp Simulator (`cmd/lampsim/`, `make sim`) models real physical lamps outside the production binary.

## Key Decisions Made

| Decision | Choice | Why |
| --- | --- | --- |
| Escalation threshold | `5 min` (`300 s`), inclusive (`>=`), optional `ESCALATION_THRESHOLD_SECONDS` env | Realistic hospitality urgency threshold with easy dev/test override while staying fixed for owners in MVP. |
| Wait timer format | `MM:SS` (`< 60m`), `H:MM:SS` (`>= 60m`), negative clock skew clamped to `00:00` | Stays legible at distance for both short waits and long test calls before S-04 dismissal exists. |
| S-03 vs S-04 scope | Pure S-03 (`/bar` without `Handled` button, no throwaway cleanup CLI) | Keeps the PR focused on the roadmap boundary; dismissal and Undo land cleanly in S-04. |
| Bar tablet pairing | `/bar/pair#XXXX-XXXX` (`GET`-safe) + manual code on `/bar`, 10 min TTL, 1 pending code/venue | Fragment hides code from logs; manual entry works on tablets without messaging apps. |
| Bar session lifecycle | `30d` sliding / `90d` max TTL, optional label, Owner Console revoke only (closes SSE immediately) | Prevents staff from accidentally unpairing a live tablet while giving owners clear multi-tablet control. |
| Owner live badges | `active_call_at` in `GET /api/v1/lamps` + owner SSE stream (`/api/v1/venue/stream`) via `EventBroker` | Flips `Idle` → `Calling now` live even when triggered externally from `make sim` or `curl`. |
| Lamp Simulator | Separate local app (`cmd/lampsim/`, `make sim`) with local proxy to `--target`; Owner Console has 2 tabs only | Zero test code or CORS hacks in production Faro; models real physical lamps (unpaired `403` → pair → `202`). |
| Device & SSE limits | Per-lamp `10 / 1 per 2s`; per-IP failed-auth (`401`/`403`) `15 / 1 per 4s` with a validated-secret cache (no time expiry); SSE `20/venue`, `200` global | Protects Neon and the 256 MB Fly VM while ensuring paired lamps that have called since the last restart are never blocked behind one restaurant NAT IP. |
| `sseprobe` cleanup | Delete `internal/sseprobe` + `SSE_PROBE_TOKEN` in S-03; verify real `/bar` on Android Chrome & iPad | Removes temporary F-02 scaffolding and validates the real bar screen on target tablet hardware. |

## Scope

**In scope:** `active_calls`, `bar_pairing_codes`, `bar_sessions` schema + RLS + `app_sys` functions; `POST /api/v1/device/call` with `pressed_ms_ago` (0–30 s) and NAT-safe limiter; `EventBroker` + SSE streams (`/api/v1/bar/stream`, `/api/v1/venue/stream`); bar tablet pairing/queue UI (`/bar`, `/bar/pair`); Owner Console 2-tab UI (`Paired Lamps`, `Bar Tablet Access`); standalone `cmd/lampsim/` (`make sim`); removal of `internal/sseprobe`; real Android Chrome & iPad verification.

**Out of scope:** Call dismissal and Undo (`S-04`), lamp editing and unpairing (`S-05`), click-count display (`FR-011`), embedded simulator in production SPA, `LISTEN/NOTIFY` multi-instance broker, periodic DB background jobs.

## Architecture / Approach

```text
cmd/lampsim (make sim) ──POST /api/v1/device/call (Bearer secret)──▶ device.Handler + Limiter
                                                                          │
                                                    authenticate_device + queue.RegisterCall (WithVenue RLS)
                                                                          │ (after commit)
Owner Console (/app) ◀──SSE /api/v1/venue/stream──── realtime.Hub (EventBroker) ────SSE /api/v1/bar/stream──▶ Bar Tablet (/bar)
```

## Phases at a Glance

| Phase | What it delivers | Key risk |
| --- | --- | --- |
| 1. DB Schema & RLS | Migration `00006` (`active_calls`, `bar_pairing_codes`, `bar_sessions`, `app_sys` fns) + isolation/catalog tests | Composite FK, column-level secret exclusion, and expand-only compatibility |
| 2. Backend Services | `barauth`, `queue`, `realtime` hub, `device` NAT-safe limiter, `lamp.List` active status | Race-free deduplication, post-commit signalling, and NAT immunity under bad-secret spam |
| 3. HTTP, SSE & Cleanup | Device, bar, and owner API/SSE handlers, `ESCALATION_THRESHOLD_SECONDS`, delete `sseprobe` | Ensuring SSE routes bypass `withRequestLimits` and close cleanly on revocation/shutdown |
| 4. Frontend UI | `useVenueStream` reconnect hook, `/bar`, `/bar/pair#CODE`, 2-tab `/app` + EN/PL + Vitest | Reconnect/watchdog accuracy, truthful `401` handling, and clock-skew-safe timers |
| 5. Simulator & Verify | Standalone `cmd/lampsim/` (`make sim`), docs sync, real Android Chrome + iPad verification | Physical tablet availability and verifying recovery across real Fly deploys |

**Prerequisites:** `S-02` (`lamp-pairing-setup`) and `F-02` (`deploy-health-baseline`) — both done on `main`.
**Estimated effort:** ~3–4 sessions across 5 phases.

## Open Risks & Assumptions

- Real-device verification requires access to a physical Android Chrome tablet/phone and physical iPadOS Safari hardware after deploying S-03 to Fly.io.
- Without `S-04` dismissal, test calls created during S-03 verification remain active in the test venue until S-04 lands (use a dedicated test venue; the runbook documents a manual SQL reset for it).
- Single Fly Machine rolling deploys briefly interrupt SSE; client reconnect (proven in F-02 on iOS Safari) must also pass on Android Chrome.
- After about 5 idle minutes Neon suspends and the next call takes about 5 s or more, missing the `< 2 s` target. S-03 measures and records this; an always-warm database must be decided before the first real venue goes live.
- Scaling beyond one Machine needs a cross-instance session-revocation signal as well as `LISTEN/NOTIFY` for queue changes.

## Success Criteria (Summary)

- Paired lamps pressing via `make sim` appear live on `/bar` in strict FIFO order within `< 2 s` p95 (database awake) with deduplicated repeat clicks, `>= 5 min` `Urgent` escalation, and zero cross-venue leakage (`403` unpaired, `401` unknown).
- Many previously validated paired lamps behind one NAT IP continue succeeding while invalid-secret bursts are rate-limited, and revoking a bar session disconnects the tablet immediately.
- All automated checks (`make lint`, `make test`, `make test-managed`, `make web-typecheck`, `make web-test`, `make build`, `make image`, `make vuln`) and real Android Chrome + iPad recovery checks pass with `internal/sseprobe` removed.
