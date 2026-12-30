# Lamp Pairing via Code and Table Assignment (S-02) — Plan Brief

> Full plan: `context/changes/lamp-pairing-setup/plan.md`

## What & Why

A restaurant owner needs to say "this lamp is mine, and it stands on table 5" without anyone else being able to claim it. This slice lets an owner pair a lamp by link or code and give it a table name. It also creates the lamp identity that S-03 needs to accept calls.

## Starting Point

Owner sign-in, one isolated venue per owner, the web console and production deployment are done (F-01, F-02, S-01). No lamp code exists yet; the console only says that pairing is coming.

## Desired End State

An operator creates lamps with `faro lamp create`. The owner opens a link such as `/pair#7K3M-Q9TX` or enters the code, types a table name and sees the lamp in the list. The link works even for a new owner who still has to sign in and create a venue.

## Key Decisions Made

| Decision | Choice | Why |
| --- | --- | --- |
| Code format | 8 characters, `7K3M-Q9TX` | Short enough to type from a label |
| Protection against guessing | 10 failed attempts per owner, then one per 30 s | An 8-character code (40 bits) needs a limit to be safe |
| Code in the list | Full code | Follows `design.md`; the owner can read it if the label wears off |
| Same table name twice | Rejected, ignoring letter case | The bar must never see two identical entries |
| Pairing your own lamp again | Rejected, showing its current name | Nothing changes silently |
| List order | Natural, by name | `Stolik 2` comes before `Stolik 10` |
| Link when signed out or without a venue | The code is kept | The link has to work on first use |
| Text limits | Name 40, description 200 | The name must be readable on the bar tablet |
| Editing and unpairing | Stay in S-05 | Matches the roadmap; only simulated lamps exist until then |
| One venue per lamp | Row lock inside a database function | Holds even when two owners pair at the same moment |

## Scope

**In scope:** lamp table and isolation, operator command, list and pairing API, attempt limit, lamp list, pairing dialog, pairing link, documentation.

**Out of scope:** editing, unpairing, lamp calls and simulator, call status, QR images, camera scanner, Wi-Fi setup, firmware.

## Architecture / Approach

`faro lamp create` → `app_sys.register_lamp` → unpaired lamp in PostgreSQL.

Owner's browser → `POST /api/v1/lamps/pair` → session gives the venue → attempt limit → `app_sys.pair_lamp` → lamp bound to the venue.

The web server can read only its own venue's lamps and can never read the device secret's hash. The code travels in the URL fragment, so it does not reach server logs.

## Phases at a Glance

| Phase | What it delivers | Key risk |
| --- | --- | --- |
| 1. Database | Lamp table, isolation, pairing functions | A policy mistake would leak lamps between venues |
| 2. Domain and CLI | Code handling, pairing service, `faro lamp create` | Secrets must appear once and never in logs |
| 3. API | List, pairing, error codes, attempt limit | The limit must hold for parallel requests |
| 4. Screen and link | List, dialog, `/pair` flow, docs | The code could get lost during sign-in or onboarding |

**Prerequisites:** none open; F-02 and S-01 are merged.
**Estimated effort:** 4 phases, each ending with a manual check.

## Open Risks & Assumptions

- The factory code never changes. After unpairing (S-05), anyone who has seen it and has an owner account can claim the lamp.
- A typo in a table name cannot be corrected until S-05.
- The attempt limit lives in memory. A deploy resets it, and running several machines would need a shared one.
- Merging to `main` migrates the production database and deploys.

## Success Criteria (Summary)

- A new owner gets from a pairing link to a named lamp in the list without entering the code again.
- A lamp already used by one restaurant cannot be paired or seen by another.
- Every failed pairing tells the owner what went wrong and what to do.
