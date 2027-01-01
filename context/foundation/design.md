---
project: "Faro"
status: draft
created: 2026-12-16
aligned_with:
  - context/foundation/prd.md
  - context/foundation/architecture.md
  - context/foundation/roadmap.md
---

# UI/UX Design Specification — Faro

## 1. Visual Direction ("Warm Lighthouse")

Faro takes its visual identity from a warm lighthouse beacon: calm, uncluttered, and legible at a glance in hospitality environments.

- **Context-aware default themes with manual switch:**
  - **Bar Queue Screen (`/bar`):** Defaults to **Warm Dark** mode to minimize glare in dimly lit restaurants and maximize contrast from 1–2 meters away.
  - **Owner Console & Onboarding (`/app`, `/login`):** Defaults to **Warm Light** mode for crisp daytime setup on laptops and tablets.
  - **Theme Switch:** Every screen exposes a lightweight Dark/Light toggle in the top header (persisted per device in `localStorage`) so staff or owners can override the default in bright daylight bars or dark back-offices.
- **Zero visual clutter:** No charts, no historical analytics, no click counters in MVP (per PRD Non-Goals). Every pixel on the bar screen serves one question: *"Which table called first, how long have they waited, and can I dismiss it safely?"*

---

## 2. Color Tokens

### Warm Dark Mode (Default for Bar Screen)

| Token | Hex / Value | Usage |
|---|---|---|
| `--f-canvas` | `#121110` | Main viewport background (warm obsidian, low glare) |
| `--f-surface` | `#1C1A18` | Standard queue row & card surface |
| `--f-surface-elev` | `#24201C` | `#1` oldest ("Next up") highlighted row & Undo banner |
| `--f-border` | `#2E2A26` | Subtle structural dividers |
| `--f-text` | `#F5F2EC` | Primary table names, timers, headings |
| `--f-muted` | `#A8A095` | Secondary descriptions, metadata labels |
| `--f-amber` | `#E59A3C` | Brand beacon accent, normal waiting status, primary CTA |
| `--f-amber-bg` | `rgba(229, 154, 60, 0.14)` | Normal waiting pill & `#1` accent tint |
| `--f-coral` | `#F06458` | Escalated urgency state (wait time ≥ 5 min by default) & destructive unpair |
| `--f-coral-bg` | `rgba(232, 86, 74, 0.16)` | Escalated queue row surface tint |
| `--f-coral-border` | `rgba(240, 100, 88, 0.65)` | Escalated row border & left accent bar |
| `--f-sage` | `#4CAF7D` | Live connection indicator & handled confirmation dot |

### Warm Light Mode (Default for Owner Console)

| Token | Hex / Value | Usage |
|---|---|---|
| `--f-canvas` | `#FAF8F5` | Main page background (warm alabaster) |
| `--f-surface` | `#FFFFFF` | Cards, lamp list rows, modals |
| `--f-surface-elev` | `#FFFBF4` | `#1` highlighted row & Undo banner in light mode |
| `--f-border` | `#E6E0D8` | Hairline dividers and input outlines |
| `--f-text` | `#1B1917` | Primary text (deep espresso) |
| `--f-muted` | `#6B655D` | Secondary descriptions & labels |
| `--f-amber` | `#C47612` | High-contrast warm amber on light surfaces |
| `--f-coral` | `#D13B30` | Escalated urgency state & destructive unpair |
| `--f-coral-bg` | `#FEF2F1` | Escalated row surface tint |
| `--f-sage` | `#2D8659` | Live status indicator & confirmations |

---

## 3. Typography & Touch Ergonomics

- **Font stack:** System UI sans-serif (`Inter` / native SF Pro on iPadOS & Roboto on Android) for zero webfont-loading delay, paired with monospace + `font-variant-numeric: tabular-nums` for all elapsed wait timers (`MM:SS`) and rank badges (`#1`, `#2`) so ticking numbers never cause horizontal layout jitter.
- **Distance legibility on Bar Screen:**
  - `#1` (oldest) table name: `28–32px` bold; timer: `28–32px` bold tabular monospace.
  - `#2+` table names: `20–24px` bold; timers: `20–24px` bold tabular monospace.
  - Minimum body/metadata size: `12–14px`.
- **Touch targets (tablet-first for iPadOS Safari & Android Chrome):**
  - `✓ Handled` button on each queue row: minimum `52–56px` height and `≥ 112px` width, aligned consistently on the right edge for fast single-hand tapping.
  - Primary modal/form controls: minimum `44px` tap height.
- **Non-color redundancy:** Urgency escalation never relies on color alone — escalated rows combine warm coral-red surface/border/timer color with an explicit **`Urgent`** badge and subtle pulsing beacon dot.

---

## 4. Screen Specifications (Mapped to Roadmap Slices)

### 4.1 Sign-In & Isolated Venue Onboarding (`S-01`)
- Centered single-column card with Faro beacon mark, owner sign-in form, and first-run venue creation (`Venue name` — strictly 1 isolated venue per owner in MVP).
- Unauthenticated requests to `/app` or `/bar` redirect cleanly to sign-in or bar-pairing instructions without leaking venue metadata.

### 4.2 Owner Console — Lamps Management (`S-02`, `S-05`)
- **Header:** Faro mark, Venue name, Theme/Language toggles, Sign out. Two section tabs: `Paired Lamps` and `Bar Tablet Access` (`S-03`). The lamp simulator is a separate local tool (§4.5), not a tab.
- **Lamps List (`S-02` + `S-03`/`S-05`):** Clean list sorted in natural name order (`Bar`, `Stolik 2`, `Stolik 10`) showing Table name, optional description, and full factory pairing code (`XXXX-XXXX`, monospace), highlighting a newly paired lamp. Live status badges (`Idle` / `Calling now`) arrive in `S-03`, and `Edit` / `Unpair` actions arrive in `S-05`.
- **Pair Lamp modal (`FR-004`):** Native `<dialog>` opened from the console or via `/pair#XXXX-XXXX` (preserving the code across sign-in and first-time venue onboarding). Single input accepting either a pasted pairing URL on any host or an 8-character Crockford base32 code (no camera scanner in MVP), plus `Table Name` (required, 1–40 chars, noting that names cannot be changed until `S-05`) and `Description` (optional, up to 200 chars). Surfaces specific EN/PL errors for invalid input, unknown code, lamp paired to another venue (`409`, leaking no details), lamp already paired in this venue (`409`, naming its current table and refreshing the list), duplicate table name (`409`), and rate-limited guessing (`429`).
- **Edit Lamp modal (`FR-005`, `S-05`):** Strictly scoped to `Table Name` and `Description`.
- **Unpair confirmation modal (`FR-006`, `S-05`):** Explicit confirmation naming the table and warning if an active call will be cleared immediately from the bar queue.

### 4.3 Owner Console — Bar Tablet Access (`S-03` Access Control)
- Dedicated view to generate a one-time bar-tablet pairing link/code (`Copy Link` + `Generate New Link`), allowing staff to open `/bar` without holding owner credentials.
- List of active bar-tablet sessions with one-tap `Revoke` action.

### 4.4 Bar Tablet Queue Screen (`S-03`, `S-04`)
- **Header:** Venue name, `Bar Screen` badge, `Live` / `Reconnecting…` connection pill, active waiting count, and Theme toggle.
- **Strict-FIFO Horizontal Row List:**
  - Sorted strictly oldest-first (`#1` at top).
  - `#1` row is visually promoted (taller padding, highlighted warm amber rank badge, `Next up` pill) so staff immediately know which table has priority.
  - Each row displays: FIFO rank (`#1`, `#2`…), Table name, optional description, status pill (`Next up` / `Waiting` → `Urgent` past fixed threshold), live ticking elapsed timer (`MM:SS`), and right-aligned `✓ Handled` button.
- **Escalation state (`FR-009`):** Crossing the fixed wait-time threshold (5 minutes by default) transitions the row's left accent bar, tint, border, timer, and `✓ Handled` CTA to warm coral-red with an `Urgent` badge.
- **Brief Undo Toast (`FR-010`):** Tapping `✓ Handled` removes the row immediately and displays a floating bottom banner (`"<Table> marked handled — Undo (Ns)"`) for the grace window. Tapping `Undo` restores the exact original timestamp and FIFO rank.
- **Empty state:** Restful centered confirmation (`"All clear — no tables waiting"`).
- **Connection drop state:** Live pill turns warm amber (`Reconnecting…`); on reconnect, the full queue snapshot refreshes automatically.

### 4.5 Standalone Lamp Simulator (`S-03`, `FR-007`)
- Local development tool (`cmd/lampsim/`, `make sim`, `http://127.0.0.1:5179`), separate from the Owner Console and the production app. English only; follows the system light/dark setting with Warm Lighthouse tokens.
- Lamps are added by pasting the output of `faro lamp create`, or one by one. Each card shows the pairing code, a link that opens pairing in the Owner Console, a large `Press Lamp` button, `Burst x5`, an optional press delay, and the last responses with their latency.
- Every press invokes the exact external `POST /api/v1/device/call` contract. Pressing an already-waiting lamp demonstrates deduplication (`202 Accepted` without duplicating rows or resetting elapsed time).
- An unpaired lamp shows `403`, and **`Add unknown lamp`** creates one Faro does not know, which shows `401`. Neither enters any venue queue.
