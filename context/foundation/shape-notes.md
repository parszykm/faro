---
project: "Faro"
context_type: greenfield
product_type: web-app
target_scale:
  users: large
  qps: moderate
  data_volume: small
timeline_budget:
  mvp_weeks: 3
  hard_deadline: null
  after_hours_only: true
created: 2026-12-14
updated: 2026-12-15
checkpoint:
  current_phase: 8
  phases_completed: [1, 2, 3, 4, 5, 6, 7]
  gray_areas_resolved:
    - topic: pain category
      decision: coordination overhead (no visible queue or wait time between dining tables and the bar)
    - topic: market insight
      decision: unvalidated — needs research on existing products, pricing, and restaurateur willingness to adopt
    - topic: primary persona
      decision: restaurant owner / manager (buys lamps online and sets up isolated venue); secondary: waiter/bartender and restaurant guest
    - topic: authentication method
      decision: account login (email + password or one-time link/code) for restaurant owner, plus dedicated bar-tablet access/session mode scoped to the venue
    - topic: role separation
      decision: two roles in MVP — Owner (manages venue, tables, lamps, and bar-tablet access) and Bar Screen / Waiter (views queue and dismisses/marks requests handled, no access to settings)
    - topic: device isolation
      decision: each physical lamp has a unique unguessable factory identity/pairing code paired to a single venue; server accepts events only for the paired venue
    - topic: mvp hardware scope
      decision: scope down — no physical lamps or ESP32-C3-MINI-1 firmware in MVP; lamps are simulated in v1 using the same call contract as future physical devices
    - topic: mvp timeline
      decision: 3 weeks of after-hours work, no hard deadline
    - topic: domain term for workspace
      decision: Venue
    - topic: bar tablet independence
      decision: standalone web app run on a separate tablet behind the bar; no integration with existing restaurant POS/kiosk systems
    - topic: repeated lamp clicks
      decision: preserves original timestamp and FIFO order without creating duplicate entries; click counter demoted to nice-to-have
    - topic: color escalation threshold
      decision: fixed wait-time threshold in MVP (not owner-configurable in v1)
    - topic: multi-venue per owner
      decision: scoped to 1 isolated venue per owner account in MVP; multiple venues per owner deferred to post-MVP
    - topic: accidental dismissal protection
      decision: brief Undo window (a few seconds) when bar staff mark a lamp as handled
    - topic: business logic rule
      decision: single-venue routed, deduplicated strict-FIFO wait queue with fixed-threshold urgency escalation and explicit dismissal with brief Undo
    - topic: key nfrs
      decision: <2s p95 bar visibility with live updates (no manual refresh), strict zero cross-venue exposure, >=7 days battery target for post-MVP physical lamp, modern tablet/desktop browser support, no long-term history retention in MVP
    - topic: product framing
      decision: web-app (paired with shared device ingestion API), large target scale (up to 10k users/venues), no hard deadline, after-hours only
    - topic: 100x scale insight
      decision: per-venue FIFO queue rule stays unchanged at 100x scale, but noisy-neighbor isolation and click-spam burst protection become critical so one venue cannot degrade another
    - topic: project name
      decision: Faro
  frs_drafted: 11
  quality_check_status: accepted
---

# Shape Notes — Faro

## Vision & Problem Statement

Restaurant guests who are ready to be served often struggle to catch a waiter's attention — they lose patience or feel awkward waving staff over. Behind the bar, staff have no reliable way to see which table requested service first or how long each table has been waiting. While this coordination gap carries no direct monetary cost for the restaurant, long wait times lead to frustrated guests and negative online reviews.

To make table-call lamps practical to sell online without on-site installation per venue, each restaurant must be able to create its own isolated venue on a shared multi-tenant backend that receives clicks from its physical table lamps and displays a live, time-ordered priority queue on a standalone tablet behind the bar. At 100x target scale, the per-venue FIFO rule stays unchanged because venues are independent, but noisy-neighbor isolation and burst-click protection become essential so one venue cannot degrade service for others. *(Note: competitive landscape, pricing, and restaurateur willingness to buy are not yet validated and are tracked in Open Questions.)*

## User & Persona

- **Primary persona — Restaurant Owner / Manager:** Runs a restaurant, orders smart table lamps online, creates an isolated venue for their location, pairs/assigns lamps to tables, and runs the standalone queue web app on a tablet behind the bar so guests do not leave negative reviews over missed service.

### Secondary personas

- **Waiter / Bartender:** Works behind the bar or on the floor; glances at the bar tablet to see which table called first and how long it has been waiting, then marks requests as handled in priority order.
- **Restaurant Guest:** Sits at a table with a smart lamp; presses the lamp when ready for service without having to wave down staff.

## Success Criteria

### Primary
- End-to-end MVP flow works in a standalone web app with simulated lamps: a restaurant owner logs in, creates an isolated venue, pairs at least one simulated lamp via an unguessable QR/pairing link with a table name and description, triggers a simulated lamp click, sees the request appear on the bar screen ordered by first-come FIFO priority with elapsed wait time and a color change after a fixed threshold, and marks it as handled (with a brief Undo option) from the app.

### Secondary
- The simulated lamp uses the exact same request contract as future physical lamps, so connecting real hardware post-MVP requires no redesign of the queue or tenant isolation.

### Guardrails
- Strict venue and device isolation: no restaurant can ever view another restaurant's lamps or calls, and one lamp can belong to at most one venue at a time.
- Strict FIFO ordering and call reliability: whoever clicked first always appears first in the queue, and valid calls are never silently dropped.

## User Stories

### US-01: Guest calls a waiter via a paired lamp and bar staff handle the request in FIFO order

- **Given** a restaurant owner has created their venue, paired at least one simulated lamp (e.g., "Table 5"), and opened the standalone queue view on a bar tablet
- **When** the simulated lamp sends a call signal (and optionally clicks again while waiting), and bar staff later mark the call as handled
- **Then** the lamp appears in the venue's live queue in strict FIFO order with elapsed wait time and a color change once the fixed wait threshold is exceeded, and is removed from the queue when marked as handled (with a brief Undo window to recover from misclicks)

#### Acceptance Criteria
- A lamp paired to Venue A never triggers a call in Venue B, and cannot be paired to Venue B while bound to Venue A
- Repeated clicks while waiting do not create duplicate queue items, reset the original wait time, or alter FIFO position
- The waiting indicator changes color once elapsed wait time passes the fixed threshold
- Marking the call as handled removes it from the active queue, and clicking Undo within a few seconds restores it with its original timestamp

## Functional Requirements

### Authentication & Venues
- FR-001: Restaurant owner can sign in to the web application to access only their own venue. Priority: must-have
  > Socrates: Counter-argument considered: full account login adds overhead compared to passwordless or static tokens in a 3-week MVP. Resolution: no counter-argument accepted; stands as written.
- FR-002: Restaurant owner can create an isolated venue (one venue per owner account in MVP) with zero visibility into other restaurants' data. Priority: must-have
  > Socrates: Counter-argument considered: supporting multiple venues per owner adds context-switching UI complexity while most early adopters run one location. Resolution: revised — MVP is scoped to one venue per owner account; multi-venue per owner deferred to post-MVP.
- FR-003: Restaurant owner can edit the name of their existing venue. Priority: nice-to-have
  > Socrates: Counter-argument considered: deleting a venue with paired lamps creates ambiguous orphaned-lamp states. Resolution: revised — venue deletion removed from MVP scope; editing venue name remains nice-to-have.

### Lamp Management
- FR-004: Restaurant owner can pair a lamp to their venue via an unguessable QR pairing link or pasted pairing code (no camera scanner required in MVP) and assign it a name and optional description, enforcing that one lamp belongs to at most one venue at a time. Priority: must-have
  > Socrates: Counter-argument considered: predictable sequential serial numbers in QR links risk unauthorized lamp hijacking, and building an in-app camera QR scanner is unnecessary overhead for simulated lamps in MVP. Resolution: revised — pairing links must use an unguessable pairing code/token, and MVP accepts link/paste without camera scanning.
- FR-005: Restaurant owner can edit a paired lamp's name and description (no additional fields in MVP). Priority: must-have
  > Socrates: Counter-argument considered: owners could delete and re-add lamps instead of editing. Resolution: kept as must-have because restaurants frequently rearrange and rename tables, scoped strictly to name and description.
- FR-006: Restaurant owner can remove (unpair) a lamp from their venue with confirmation, automatically clearing any active queue call for that lamp so it no longer triggers calls for that venue. Priority: must-have
  > Socrates: Counter-argument considered: accidental removal cuts off a live table, and unpairing a lamp with an active call would leave a ghost item in the queue. Resolution: revised — requires explicit confirmation and automatically clears any active call for the unpaired lamp.

### Call Simulation & Live Bar Queue
- FR-007: Simulated lamp can send a call signal through a minimalist simulator panel using the lamp's unique identity via the exact same external device request contract planned for future physical lamps (including testing rejection of unpaired lamps). Priority: must-have
  > Socrates: Counter-argument considered: a simulator that bypasses device auth fails to test real isolation, while an elaborate simulator UI consumes limited MVP time. Resolution: revised — minimalist simulator panel invoking the exact external device contract planned for physical lamps.
- FR-008: System deduplicates repeated clicks on an already-waiting lamp, preserving its original timestamp and FIFO position; only dismissal (or unpairing) removes the lamp from the queue. Priority: must-have
  > Socrates: Counter-argument considered: tracking click count on repeated clicks may unnecessarily stress staff when wait time suffices. Resolution: split — FIFO deduplication and timestamp preservation stay must-have here; click counter moved to FR-011 as nice-to-have.
- FR-009: Bar staff can view the live active queue for their venue in strict FIFO order (oldest first), showing each waiting lamp's name, elapsed wait time, and a color change after a fixed wait-time threshold. Priority: must-have
  > Socrates: Counter-argument considered: distance readability in a busy bar and live connection-loss indicators might be needed. Resolution: no counter-argument accepted for MVP; stands as written.
- FR-010: Bar staff can mark a waiting lamp as handled from the app, removing it from the active queue, with a brief Undo option (a few seconds) to recover from accidental taps. Priority: must-have
  > Socrates: Counter-argument considered: hurried staff can tap the wrong table and silently lose a waiting guest. Resolution: revised — added a brief Undo window (a few seconds) after dismissal.
- FR-011: System tracks and displays the repeated click count for an already-waiting lamp so staff can see guest impatience. Priority: nice-to-have
  > Socrates: Counter-argument considered: displaying click counts can stress waitstaff unnecessarily while elapsed wait time already communicates urgency. Resolution: demoted from must-have (split out of FR-008) to nice-to-have.

## Non-Functional Requirements

- A lamp click becomes visible on the corresponding venue's bar screen within `< 2 s` (p95), updating live during restaurant service hours without requiring staff to manually reload the page.
- Venues are strictly isolated at the boundary: no venue's lamps, active calls, or configuration are ever visible to another venue or to unauthenticated requesters, and signals from unpaired lamps are rejected.
- Onboarding a new venue requires zero per-client deployment or installation, keeping marginal per-venue operating cost minimal as the number of active venues scales, and burst activity in one venue does not degrade queue visibility in another.
- The web application works without installation on the latest two major versions of mainstream tablet browsers (iPadOS Safari and Android Chrome) as well as desktop browsers.
- Handled calls require no long-term historical retention in MVP beyond the active queue state and the brief Undo window.
- Future physical lamps (post-MVP hardware target) operate on battery power for `≥ 7 days` of typical restaurant service on a single charge.

## Business Logic

Every incoming lamp signal is routed exclusively to its single paired venue and placed into a deduplicated, strict-FIFO wait queue that escalates urgency once elapsed wait time crosses a fixed threshold, remaining active until staff explicitly dismiss it (with a brief Undo window).

The rule consumes four user-facing inputs: lamp-to-venue pairing bindings (each lamp bound to at most one venue with a table name and optional description), incoming lamp click signals carrying the lamp's unique identity, elapsed wall-clock time since the first active click, and staff actions (dismissing a waiting lamp, undoing a dismissal within a few seconds, or unpairing a lamp). Signals from unpaired lamps are ignored and never enter any queue.

The output is a strictly isolated, live, oldest-first ordered list of waiting tables for each venue, where each entry shows its table name, elapsed wait duration, and visual urgency state (normal vs. escalated once wait time exceeds the fixed threshold). Repeated clicks from an already-waiting lamp do not create duplicate entries, do not reset elapsed time, and do not reorder the queue.

Staff encounter this rule continuously on the bar tablet: tables surface automatically in exact first-come order as guests tap their lamps, visually escalate when waits grow long, and leave the queue only when staff mark them handled (with a few-second Undo safety net) or when the owner unpairs the lamp.

## Access Control

- **Authentication:** Restaurant owners authenticate with an account (email + password, or one-time login link/code). The standalone bar tablet operates via a dedicated venue-scoped access/session mode so staff can use the queue without holding the owner's credentials and without integrating with existing POS/payment kiosks.
- **Roles (MVP):**
  - **Owner:** Creates and manages their restaurant venue, pairs/edits/removes lamps, assigns table names/descriptions, and manages bar-tablet access.
  - **Bar Screen / Waiter:** Views the live call queue and wait timers for their assigned venue only, and marks calls as handled. Cannot access venue or device settings.
- **Unauthenticated access:** Blocked from all venue management and live queue views.
- **Tenant & device isolation:** Venues are strictly isolated — no restaurant can view another restaurant's lamps, calls, or venue data. Each lamp carries a unique unguessable identity/key paired to at most one venue; requests from unpaired or unassigned lamps are rejected and cannot reach any venue queue.

## Non-Goals

- **No physical lamp hardware, firmware, or device network provisioning in MVP** — MVP uses simulated lamps sharing the future device request contract to keep first delivery within 3 weeks.
- **No integration with restaurant POS, ordering, or payment kiosks** — The system runs as a standalone web application on a separate tablet behind the bar.
- **No multi-venue management per owner account or venue deletion in MVP** — Scoped to one isolated venue per owner account to avoid context-switching UI and orphaned-lamp edge cases in v1.
- **No in-app camera QR scanner, owner-configurable wait threshold, or lamp-side call dismissal in MVP** — Pairing uses link/paste, escalation threshold is fixed, and dismissal happens only from the bar app.
- **No call history analytics, click-count display (nice-to-have), e-commerce storefront/subscriptions, or native iOS/Android apps in MVP** — Focuses strictly on proving the multi-tenant live queue loop.
- **No offline-first guarantee or multi-region SLA in MVP** — Assumes an online browser connection for the bar tablet and single-region baseline operation in v1.

## Open Questions

1. **Market & competitor research** — Do comparable smart table-lamp / call systems already exist, what do they cost, and are restaurant owners willing to adopt them? Owner: user. Resolve before major investment.
2. **Product surface nuance** — `product_type` is recorded as `web-app`, paired with a shared device-event ingestion API for simulated and future physical lamps. Owner: downstream tech-stack selection.

## Quality cross-check

- Status: `accepted` (2026-12-15)
- Access Control: present
- Business Logic: present
- Project artifacts: present
- Timeline-cost acknowledgment: present (`mvp_weeks: 3`)
- Non-Goals: present (6 entries)
- Preserved behavior: n/a (greenfield)
- Gaps: none

## Forward: tech-stack

- Embedded hardware module specified by user (post-MVP hardware target): `ESP32-C3-MINI-1` with Wi-Fi connectivity/provisioning, battery-powered (`≥ 7 days` typical service per charge — low power consumption is critical for device communication protocol and sleep/wake lifecycle).
- Multi-tenant shared backend handling lamp events with strict venue isolation between restaurants, optimized for minimal cost per tenant at high client counts and resilient against noisy-neighbor / click-spam bursts.
- MVP runs as a standalone web app + device-event API with simulated lamps sharing the future hardware request contract (no POS/kiosk integration).
