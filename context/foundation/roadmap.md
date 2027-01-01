---
project: "Faro"
version: 1
status: draft
created: 2026-12-15
updated: 2027-01-01
prd_version: 1
main_goal: quality
top_blocker: skills
milestone_id: isolated-live-queue-mvp
milestone_seq: 1
milestone_status: open
---

# Roadmap: Faro

> Derived from `context/foundation/prd.md` (v1) + auto-researched codebase baseline.
> Edit-in-place; archive when superseded.
> Slices below are listed in dependency order. The "At a glance" table is the index.

## Milestone

**M-1: Isolated Live Queue MVP** — Status: open

- **Intent:** Prove the complete multi-tenant table-call loop end-to-end with simulated lamps sharing the future physical device contract, strict cross-venue isolation, live strict-FIFO bar queue display with urgency escalation, and safe dismissal with brief Undo.
- **Source materials:** `context/foundation/prd.md` (v1)
- **Done when:** every `F-NN` and `S-NN` below is `done`, and an owner can create an isolated venue, pair a simulated lamp, trigger calls visible live under 2 s p95 in strict FIFO order on a bar tablet session, handle/undo calls, and edit/unpair lamps with zero cross-venue leakage.
- **Scope anchors:** `US-01`, `FR-001`, `FR-002`, `FR-004`, `FR-005`, `FR-006`, `FR-007`, `FR-008`, `FR-009`, `FR-010`

## Vision recap

Restaurant guests ready for service struggle to catch staff attention, while bar staff have no reliable way to see which table called first or how long it has been waiting—leading to frustrated guests and negative reviews. Faro lets each restaurant create its own isolated venue on a shared multi-tenant service that receives table-lamp clicks and shows a live, oldest-first priority queue on a standalone bar tablet, without on-site installation per venue.

## North star

**S-03: Simulated lamp calls and live FIFO bar queue** — proves the entire domain rule (single-venue routing, deduplicated strict-FIFO ordering, fixed-threshold color escalation, rejection of unpaired lamps, and live delivery under 2 s p95) end-to-end through the external device contract planned for future physical lamps.

> _North star_ — the smallest end-to-end slice whose successful delivery proves the product's main idea works in practice, placed as early as its prerequisites allow because everything else only matters if this core loop holds.

## At a glance

| ID   | Change ID                 | Outcome (user can …)                                                                                                                                                                                                                 | Prerequisites | PRD refs                                                                                                    | Status   |
| ---- | ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------- | ----------------------------------------------------------------------------------------------------------- | -------- |
| F-01 | tenant-isolation-baseline | (foundation) Minimal runtime skeleton, tenant-scoped persistence boundary, and automated cross-tenant isolation test harness are in place                                                                                            | —             | Access Control, NFR (venue isolation), Guardrail (isolation)                                                | done     |
| F-02 | deploy-health-baseline    | (foundation) Minimal deployable build, runtime health endpoint, and basic structured logging are live on the target host, with the three-role model verified on the managed database and a live connection verified on a real tablet | F-01          | NFR (zero per-client deployment, browser support)                                                           | done     |
| S-01 | owner-venue-onboarding    | Restaurant owner can sign in and create their single isolated venue with verified zero visibility into other restaurants                                                                                                             | F-01, F-02    | US-01, FR-001, FR-002, Access Control                                                                       | done     |
| S-02 | lamp-pairing-setup        | Restaurant owner can pair a lamp via an unguessable pairing link or code with table name and description, enforcing at most one venue per lamp                                                                                       | S-01          | US-01, FR-004, Guardrail (one lamp per venue)                                                               | done        |
| S-03 | live-fifo-bar-queue       | Bar staff on a venue-scoped bar tablet session can see simulated lamp calls (via the external device contract, rejecting unpaired lamps) live in strict FIFO order with deduplication, elapsed time, and fixed-threshold escalation  | S-02, F-02    | US-01, FR-007, FR-008, FR-009, Business Logic, Access Control, NFR (< 2 s live visibility, burst isolation) | done     |
| S-04 | bar-call-dismiss-undo     | Bar staff can mark a waiting lamp as handled to remove it from the active queue and recover from accidental taps via a brief Undo window that restores the original timestamp and FIFO position                                      | S-03          | US-01, FR-010, Business Logic, NFR (no long-term history retention)                                         | proposed |
| S-05 | paired-lamp-management    | Restaurant owner can edit a paired lamp's name and description or unpair it with confirmation, automatically clearing any active call for that lamp                                                                                  | S-03          | US-01, FR-005, FR-006                                                                                       | proposed |

## Streams

Navigation aid — groups items that share a Prerequisites chain. Canonical ordering still lives in the dependency graph below; this table is the proposed reading order across parallel tracks.

| Stream | Theme                              | Chain                                               | Note                                                                                               |
| ------ | ---------------------------------- | --------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| A      | Venue onboarding & live queue core | `F-01` → `F-02` → `S-01` → `S-02` → `S-03` → `S-04` | Main quality-first path anchored on strict tenant isolation and the core FIFO call-to-dismiss loop |
| B      | Hardware feasibility               | ESP32 spike                                         | Independent of the milestone and not required to close it; see Parallel Experiment                 |
| C      | Paired lamp lifecycle              | `S-05`                                              | Branches from Stream A at `S-03` and runs parallel with `S-04` once active queue state exists      |

## Baseline

What's already in place in the codebase as of `2026-12-15` (auto-researched + user-confirmed).
Foundations below assume these are present and do NOT re-scaffold them.

- **Frontend:** absent — no web UI source directory, package manifest, or build setup exists yet.
- **Backend / API:** partial — only `go.mod` (`module github.com/parszykm/faro`) exists on disk; no application source files, entrypoints, or handlers exist yet.
- **Data:** absent — no database driver configuration, migrations, or local database setup exists yet.
- **Auth:** absent — no owner authentication, bar-tablet session flow, or access-control middleware exists yet.
- **Deploy / infra:** absent — no container build definition, hosting config, or CI workflow exists yet.
- **Observability:** absent — no structured logging, health checks, or runtime error reporting exists yet.

## Foundations

### F-01: Multi-tenant isolation boundary and verification baseline

- **Outcome:** (foundation) Minimal runtime skeleton, tenant-scoped persistence boundary, and automated cross-tenant isolation test harness are in place so every downstream vertical slice can enforce and prove zero cross-venue exposure from the start.
- **Change ID:** tenant-isolation-baseline
- **PRD refs:** Access Control, NFR (venue isolation), Guardrail (isolation)
- **Unlocks:** `S-01`, `S-02`, `S-03`, automated cross-tenant isolation verification path
- **Prerequisites:** —
- **Parallel with:** —
- **Blockers:** —
- **Unknowns:** —
- **Risk:** Sequenced first because quality is the primary goal and tenant isolation is a binding guardrail; retrofitting fail-closed tenant boundaries after user features land risks silent cross-venue leaks.
- **Status:** done

### F-02: Deployment and runtime health baseline

- **Outcome:** (foundation) Minimal deployable build, runtime health endpoint, and basic structured logging are live on the target host so real tablet browsers and external device calls can be verified continuously.
- **Change ID:** deploy-health-baseline
- **PRD refs:** NFR (zero per-client deployment, browser support)
- **Unlocks:** `S-01` and all later slices, live tablet browser and external-endpoint verification path
- **Prerequisites:** F-01
- **Parallel with:** —
- **Blockers:** —
- **Verify first:** the role bootstrap and all F-01 migrations run on Neon as designed. This decides the database provider, so it comes before any other F-02 work.
- **Also verify:** a minimal SSE stream on a real tablet survives a quiet period, a sleep/wake cycle, a deploy, and a forced `502`.
- **Unknowns:** —
- **Risk:** Sequenced before all user-facing slices because the managed database may reject the F-01 role model, and because unfamiliar deployment mechanics are the top blocker; proving the deploy, health check, and live-connection timeout behavior early prevents last-minute hosting surprises.
- **Status:** done

## Slices

### S-01: Owner sign-in and isolated venue onboarding

- **Outcome:** Restaurant owner can sign in and create their single isolated venue with verified zero visibility into other restaurants.
- **Change ID:** owner-venue-onboarding
- **PRD refs:** US-01, FR-001, FR-002, Access Control
- **Prerequisites:** F-01, F-02
- **Parallel with:** —
- **Blockers:** —
- **Decided (2026-12-22):** email + password; accounts are created manually by the operator, with no public sign-up or email provider in MVP.
- **Unknowns:** —
- **Risk:** Must precede lamp pairing and queue views because every downstream capability depends on an authenticated owner bound to a single isolated venue.
- **Status:** done

### S-02: Lamp pairing via unguessable code and table assignment

- **Outcome:** Restaurant owner can pair a lamp via an unguessable pairing link or code with table name and description, enforcing at most one venue per lamp.
- **Change ID:** lamp-pairing-setup
- **PRD refs:** US-01, FR-004, Guardrail (one lamp per venue)
- **Prerequisites:** S-01
- **Parallel with:** —
- **Blockers:** —
- **Decided (2026-12-22):** a seed command generates test lamps and prints each pairing code and device secret once.
- **Unknowns:** —
- **Risk:** Enforcing unguessable pairing tokens and strict one-venue ownership here prevents lamp hijacking and establishes the device identity contract consumed by the call simulator.
- **Status:** done

### S-03: Simulated lamp calls and live FIFO bar queue

- **Outcome:** Bar staff on a venue-scoped bar tablet session can see simulated lamp calls (via the external device contract, rejecting unpaired lamps) live in strict FIFO order with deduplication, elapsed time, and fixed-threshold escalation.
- **Change ID:** live-fifo-bar-queue
- **PRD refs:** US-01, FR-007, FR-008, FR-009, Business Logic, Access Control, NFR (< 2 s live visibility, burst isolation)
- **Prerequisites:** S-02, F-02
- **Parallel with:** —
- **Blockers:** —
- **Unknowns:**
  - Confirm exact fixed wait-time duration that triggers color escalation in MVP (e.g., 3 or 5 minutes) — Owner: user. Block: no.
- **Must verify:** the bar screen recovers by itself after a dropped connection, a `502`, and a tablet wake-up on real Android Chrome (deferred from F-02 when no Android device was available) and physical iPadOS Safari hardware; many lamps behind one IP are not rate-limited.
- **Clean-up:** remove the temporary F-02 probe: `internal/sseprobe`, `SSE_PROBE_TOKEN`, and its runbook section.
- **Risk:** Main end-to-end product loop and highest technical-learning surface (live delivery under 2 s p95, atomic FIFO deduplication, burst protection, and bar-tablet access without owner credentials); verifying it end-to-end on the deployed host proves the product works.
- **Status:** done

### S-04: Bar call dismissal and brief Undo safety net

- **Outcome:** Bar staff can mark a waiting lamp as handled to remove it from the active queue and recover from accidental taps via a brief Undo window that restores the original timestamp and FIFO position.
- **Change ID:** bar-call-dismiss-undo
- **PRD refs:** US-01, FR-010, Business Logic, NFR (no long-term history retention)
- **Prerequisites:** S-03
- **Parallel with:** S-05
- **Blockers:** —
- **Decided (2026-12-22):** a guest click during the Undo window creates a new call; Undo merges it into the original, keeping the original timestamp and position.
- **Unknowns:**
  - Confirm exact Undo window length (e.g., 5 or 10 seconds) — Owner: user. Block: no.
- **Risk:** Separating dismissal/Undo from initial live-queue delivery keeps both plans focused while ensuring accidental-tap recovery preserves exact FIFO ordering without retaining long-term history.
- **Status:** proposed

### S-05: Paired lamp editing and safe unpairing

- **Outcome:** Restaurant owner can edit a paired lamp's name and description or unpair it with confirmation, automatically clearing any active call for that lamp.
- **Change ID:** paired-lamp-management
- **PRD refs:** US-01, FR-005, FR-006
- **Prerequisites:** S-03
- **Parallel with:** S-04
- **Blockers:** —
- **Unknowns:** —
- **Must verify:** a click racing with an unpair never leaves a call behind.
- **Risk:** Sequenced after the active queue exists so unpairing can be verified end-to-end to clear active calls atomically and never leave ghost entries on the bar screen.
- **Status:** proposed

## Parallel Experiment (outside the milestone)

**ESP32 feasibility spike** — on a development board, measure press-to-screen latency (including Wi-Fi wake and TLS) and power draw (including the light). It informs the hardware decision and may change the device contract, so run it before S-03 freezes that contract if possible. It is not MVP firmware and does not block the milestone.

## Before Firmware or the First Pilot

**Project-owned domain** — the service runs on `parszykm-faro.fly.dev`. Lamps and bar tablets keep the address they were set up with, so move to a domain the project owns before any firmware ships or the first restaurant starts.

## Backlog Handoff

| Roadmap ID | Change ID                 | Suggested issue title                                                                      | Ready for `/10x-plan` | Notes                                     |
| ---------- | ------------------------- | ------------------------------------------------------------------------------------------ | --------------------- | ----------------------------------------- |
| F-01       | tenant-isolation-baseline | Establish multi-tenant isolation boundary and cross-tenant verification harness            | yes                   | Run `/10x-plan tenant-isolation-baseline` |
| F-02       | deploy-health-baseline    | Set up minimal deployable build, health check, and structured logging                      | no                    | Waiting on `F-01`                         |
| S-01       | owner-venue-onboarding    | Owner sign-in and isolated single-venue creation                                           | no                    | Waiting on `F-02`                         |
| S-02       | lamp-pairing-setup        | Pair lamps via unguessable code with table name/description and 1-venue enforcement        | no                    | Waiting on `S-01`                         |
| S-03       | live-fifo-bar-queue       | Simulated device call contract, deduplicated strict-FIFO queue, and live bar tablet screen | no                    | North star; waiting on `S-02`             |
| S-04       | bar-call-dismiss-undo     | Mark waiting lamp handled with brief Undo window restoring original FIFO position          | no                    | Waiting on `S-03`; parallel with `S-05`   |
| S-05       | paired-lamp-management    | Edit paired lamp name/description and unpair with confirmation clearing active calls       | no                    | Waiting on `S-03`; parallel with `S-04`   |

## Open Roadmap Questions

1. **Market & competitor research** — Do comparable smart table-lamp / call systems already exist, what do they cost, and are restaurant owners willing to adopt them? Owner: user. Block: none for MVP build (resolve before major commercial/hardware investment).
2. **Product surface nuance** — `product_type` is recorded as `web-app`, paired with a shared device-event ingestion endpoint for simulated and future physical lamps. Owner: resolved in tech-stack & architecture foundation docs. Block: none.

## Parked

- **Edit existing venue name (`FR-003`)** — Why parked: PRD nice-to-have; deferred past MVP core loop.
- **Display repeated click count on waiting lamps (`FR-011`)** — Why parked: PRD nice-to-have and explicitly listed in PRD `## Non-Goals` to avoid stressing staff when wait time suffices.
- **Physical lamp hardware, firmware, and device network provisioning** — Why parked: PRD `## Non-Goals`; MVP validates the shared device contract via simulated lamps first.
- **POS, ordering, and payment kiosk integrations** — Why parked: PRD `## Non-Goals`; standalone bar tablet web app only.
- **Multi-venue management per owner account and venue deletion** — Why parked: PRD `## Non-Goals`; scoped to 1 isolated venue per owner in MVP to avoid orphaned-lamp edge cases.
- **In-app camera QR scanner, owner-configurable wait threshold, and lamp-side dismissal** — Why parked: PRD `## Non-Goals`; pairing uses link/paste, escalation threshold is fixed, and dismissal happens from the bar app.
- **Call history analytics, e-commerce storefront/subscriptions, and native mobile apps** — Why parked: PRD `## Non-Goals`; MVP focuses strictly on the multi-tenant live queue loop.
- **Offline-first guarantee and multi-region SLA** — Why parked: PRD `## Non-Goals`; single-region online browser baseline in MVP.

## Milestone History

## Done

- **F-01: (foundation) Minimal runtime skeleton, tenant-scoped persistence boundary, and automated cross-tenant isolation test harness are in place so every downstream vertical slice can enforce and prove zero cross-venue exposure from the start.** — Archived 2026-12-22 → `context/archive/2026-12-16-tenant-isolation-baseline/`. Lesson: —.
- **S-01: Restaurant owner can sign in and create their single isolated venue with verified zero visibility into other restaurants.** — Archived 2026-12-30 → `context/archive/2026-12-22-owner-venue-onboarding/`. Lesson: —.
- **F-02: (foundation) Minimal deployable build, runtime health endpoint, and basic structured logging are live on the target host so real tablet browsers and external device calls can be verified continuously.** — Archived 2026-12-30 → `context/archive/2026-12-22-deploy-health-baseline/`. Lesson: —.
- **S-02: Restaurant owner can pair a lamp via an unguessable pairing link or code with table name and description, enforcing at most one venue per lamp.** — Archived 2026-12-30 → `context/archive/2026-12-30-lamp-pairing-setup/`. Lesson: —.
- **S-03: Bar staff on a venue-scoped bar tablet session can see simulated lamp calls (via the external device contract, rejecting unpaired lamps) live in strict FIFO order with deduplication, elapsed time, and fixed-threshold escalation.** — Archived 2027-01-01 → `context/archive/2026-12-31-live-fifo-bar-queue/`. Lesson: —.
