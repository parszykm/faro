# Lamp Pairing via Code and Table Assignment (S-02) Implementation Plan

## Overview

Implement roadmap slice `S-02` (`lamp-pairing-setup`): an operator registers lamps with a CLI command, and a signed-in owner pairs a lamp to their venue with a pairing link or a typed or pasted code, giving it a table name and an optional description. A lamp belongs to at most one venue, enforced in PostgreSQL.

Pairing is a database binding only. The lamp itself takes no part and can be switched off. The slice also creates the device identity (`device_secret_hash`) that S-03 will use to authenticate calls.

## Current State Analysis

- **Foundations are merged.** F-01, F-02 and S-01 are on `main` (`7dad9ee`). This change lives on `feat/s02-lamp-pairing-setup`.
- **No lamp code exists.** The last migration is `00004_owners_and_sessions.sql`.
- **The venue comes from the session.** `requireOwnerSession` puts an `auth.Session` with a server-resolved `VenueID` (nil before onboarding) in the request context (`internal/httpapi/session.go`).
- **API middleware is ready.** `OwnerAPI.Register` composes security headers, `no-store`, request limits, the same-origin guard and the session check (`internal/httpapi/owner_api.go:76-91`).
- **Error bodies carry only `error`.** `errorResponse` has a single text field (`internal/httpapi/json.go:15-17`), so the UI cannot tell several `409` causes apart.
- **The token-bucket LRU is reusable but unexported.** `bucketLRU` lives in `internal/auth/ratelimit.go:135-181`.
- **The login page drops its target.** An authenticated visitor is always sent to `/app` with no state (`web/src/pages/LoginPage.tsx:18-20`), so a pairing link opened while signed out would lose its code.
- **`app_definer` cannot call `app_current_venue_id()`.** `00001_rls_foundation.sql` grants `EXECUTE` to `app_user` only.

## Desired End State

1. `faro lamp create --count N` registers unpaired lamps and prints each pairing code, optional pairing link and device secret once. Only the secret's SHA-256 hash is stored.
2. An owner opens `/pair#7K3M-Q9TX`, or types or pastes a code or link in the console, enters a table name and pairs the lamp. The code survives sign-in and first-time venue creation.
3. The console lists the venue's lamps in natural name order (`Bar`, `Stolik 2`, `Stolik 10`), with name, description and full pairing code.
4. Failures are specific: unknown code, lamp in another venue, lamp already yours (with its current name), table name taken, and too many failed attempts.
5. `make lint`, `make test`, `make test-managed`, `make web-typecheck`, `make web-test` and `make build` pass.

### Key Discoveries:

The schema and both functions were prototyped on 2026-12-30 against local PostgreSQL 17 in a throwaway database:

- Two venues racing for one lamp: `FOR UPDATE` gives exactly one winner, and the loser gets `paired_elsewhere`.
- `lower(name COLLATE pg_catalog.pg_c_utf8)` in a unique index treats `OGRÓDEK 1` and `ogródek 1` as the same name. The same name in two venues is allowed.
- With column-level grants, `app_user` cannot read `device_secret_hash`, update `lamps`, or call `register_lamp`.
- `register_lamp` returns `false` on a pairing-code collision, so the CLI can retry inside its transaction.
- Session tokens are hashed over the decoded raw bytes, not the encoded text (`internal/auth/service.go:307-326`). Device secrets follow the same rule.
- Any path outside `/api/` and `/assets/` falls back to `index.html` (`internal/httpapi/spa.go`), so `/pair` needs no server route.

## What We're NOT Doing

- No editing or unpairing (S-05). A typo in a table name stays, and keeps that name taken, until S-05. The form says so.
- No device endpoint, device-secret lookup, simulator, `active_calls`, or `(id, venue_id)` unique constraint (S-03).
- No `Idle` / `Calling now` badge, no `Edit` / `Unpair` buttons, and no placeholder tabs for later slices.
- No QR image generation, label printing or in-app camera scanner. The CLI prints text.
- No Wi-Fi provisioning or firmware (post-MVP).
- No code rotation. The factory code stays valid for the lamp's lifetime.
- No duplicate table names, not even with a confirmation. A large table with two lamps uses names such as `Stolik 5 A` and `Stolik 5 B`.
- No renaming by pairing a lamp again.

## Implementation Approach

Build bottom-up, as S-01 did: database boundary, then domain and CLI, then HTTP, then UI. The database alone enforces one venue per lamp and unique names per venue. Go normalizes input and maps outcomes, and the UI translates stable error codes into EN/PL text.

## Critical Implementation Details

- **The rate limit is a security control.** The chosen 8-character code has 40 bits and is stored and shown in full. Guessing is impractical only with a limit, so the pairing endpoint must never ship without it.
- **Reserve before the lookup.** Take a token before the database call and refund it unless the result is `unknown_code` or `paired_elsewhere`. Checking first and charging afterwards would let parallel requests exceed the limit. Refunds keep an owner who sets up 30 lamps from being blocked.
- **The code never reaches server logs.** It travels in the URL fragment, which browsers do not send, and in the JSON body. Handlers and the CLI must not log codes or secrets.
- **Explicit columns only.** `app_user` has column-level `SELECT`, so `SELECT *` on `lamps` fails. This is intended.
- **Expand-only migration.** `00005` adds objects and changes no existing table, so the previous binary keeps working while it runs.

---

## Phase 1: Lamp Schema, Pairing Functions & Isolation Tests

### Overview

Create `public.lamps` and two narrow `app_sys` functions, and prove isolation between venues.

### Changes Required:

#### 1. Lamps migration

**File**: `migrations/00005_lamps.sql`

**Intent**: Add the device registry with fail-closed RLS. `app_user` can only read its own venue's lamps; every write goes through a function.

**Contract**:

- Table `public.lamps`:
  - `id uuid PRIMARY KEY`
  - `pairing_code text NOT NULL`, unique, `CHECK (pairing_code ~ '^[0-9A-HJKMNP-TV-Z]{8}$')`. The global unique constraint is safe because the value is server-generated.
  - `device_secret_hash bytea NOT NULL UNIQUE CHECK (octet_length(device_secret_hash) = 32)`
  - `venue_id uuid NULL REFERENCES public.venues (id)`
  - `name text`, trimmed, 1–40 characters
  - `description text`, 1–200 characters, `NULL` when empty
  - `created_at timestamptz NOT NULL DEFAULT now()`, `paired_at timestamptz`
  - `lamps_pairing_state_check`: either `venue_id`, `name`, `description` and `paired_at` are all `NULL`, or `venue_id`, `name` and `paired_at` are all set.
- Unique index `lamps_venue_id_name_key ON public.lamps (venue_id, lower(name COLLATE pg_catalog.pg_c_utf8))`. The explicit collation keeps case folding identical on local, CI and Neon databases.
- `ENABLE` and `FORCE ROW LEVEL SECURITY`, with policies:
  - `app_user`: `FOR SELECT USING (venue_id = public.app_current_venue_id())`
  - `app_definer`: `FOR SELECT USING (true)`; `FOR INSERT WITH CHECK (venue_id IS NULL)`; `FOR UPDATE USING (true) WITH CHECK (venue_id = public.app_current_venue_id())`. S-05 extends the update policy for unpairing.
- Column-level grants:
  - `app_user`: `SELECT (id, pairing_code, venue_id, name, description, paired_at)`
  - `app_definer`: `SELECT (id, pairing_code, venue_id, name)`, `INSERT (id, pairing_code, device_secret_hash)`, `UPDATE (venue_id, name, description, paired_at)`
- `GRANT EXECUTE ON FUNCTION public.app_current_venue_id() TO app_definer`.
- `app_sys.register_lamp(p_id uuid, p_pairing_code text, p_device_secret_hash bytea) RETURNS boolean`, executable by `app_migrator` only. Uses `ON CONFLICT (pairing_code) DO NOTHING` and returns whether a row was inserted.
- `app_sys.pair_lamp(p_pairing_code text, p_name text, p_description text) RETURNS TABLE (outcome text, lamp_id uuid, current_name text)`, executable by `app_user` only:
  - Reads the venue from `app_current_venue_id()` and raises `insufficient_privilege` when it is `NULL`. It takes no venue argument.
  - Locks the lamp row with `FOR UPDATE`, then returns `unknown_code`, `already_paired` (own venue, with `lamp_id` and `current_name`), `paired_elsewhere` (no identifiers), or `paired` after updating the row.
  - Lets a `23505` on `lamps_venue_id_name_key` propagate, so the transaction rolls back.
- Both functions follow the `app_sys` rules: owner `app_definer`, pinned `search_path`, schema-qualified objects, nothing granted to `PUBLIC`.
- `Down` drops both functions and the table, then revokes the new grant from `app_definer`.

#### 2. Isolation tests

**File**: `internal/db/lamps_test.go`

**Intent**: Prove the boundary at SQL level with two venues, reusing the helpers in `isolation_test.go`.

**Contract**: Tests cover:

- Venue A sees only its own lamps, and never unpaired ones. Without a venue nothing is visible and `pair_lamp` fails with `42501`.
- `app_user` gets `42501` when reading `device_secret_hash`, on direct `INSERT`, `UPDATE` or `DELETE`, and when calling `register_lamp`.
- All four outcomes. `paired_elsewhere` returns no identifiers and leaves the other venue's row unchanged.
- Two venues pairing the same lamp concurrently: exactly one gets `paired`.
- `OGRÓDEK 1` and `ogródek 1` conflict in one venue and are allowed in two. A conflict leaves the lamp unpaired.

### Success Criteria:

#### Automated Verification:

- Migration applies to the dev database: `make migrate`
- Lamp isolation, catalog and round-trip tests pass: `make test`
- Managed-Postgres path passes: `make test-managed`
- Linting passes: `make lint`

#### Manual Verification:

- Review confirms that `pair_lamp` and `register_lamp` are the only new `SECURITY DEFINER` functions and return only the listed columns

**Implementation Note**: After this phase and its automated checks pass, pause for manual confirmation before the next phase.

---

## Phase 2: Lamp Domain Package & Operator CLI

### Overview

Add code handling, pairing and listing in `internal/lamp`, and the command that creates simulated lamps.

### Changes Required:

#### 1. Codes and secrets

**File**: `internal/lamp/code.go`

**Intent**: Be the single definition of how codes and device secrets are generated, normalized, displayed and hashed.

**Contract**:

- The alphabet is Crockford base32 (no `I`, `L`, `O`, `U`). Generate 8 characters from 5 bytes of `crypto/rand`.
- `NormalizePairingCode` upper-cases, removes hyphens and whitespace, maps `O` to `0` and `I`/`L` to `1`, and rejects anything else with `ErrInvalidCode`.
- `FormatPairingCode` returns `XXXX-XXXX`. The database stores the 8 characters without a hyphen.
- A device secret is 32 random bytes in unpadded base64url. The exported hash function returns the SHA-256 of the decoded bytes, so S-03 can use the same function.

#### 2. Lamp service

**File**: `internal/lamp/service.go`

**Intent**: Validate input, pair and list lamps strictly inside `WithVenue`.

**Contract**:

- `NormalizeName`: NFC-normalize, trim, reject control characters (`unicode.IsControl`, checked before collapsing whitespace so `\t`, `\n`, and `\r` are rejected rather than collapsed), collapse internal spaces, require 1–40 code points. This makes `Stolik  5` equal to `Stolik 5`. Uses `golang.org/x/text/unicode/norm`, which becomes a direct dependency. Invisible format characters (`unicode.Cf`) are removed first, except a zero-width joiner inside an emoji (added after implementation review, F5).
- `NormalizeDescription`: the same steps, at most 200 code points; empty means none.
- `Pair(ctx, venueID, code, name, description) (Lamp, error)` calls `pair_lamp` and, on success, reads the lamp in the same transaction. Errors: `ErrUnknownCode`, `ErrPairedElsewhere`, `ErrNameTaken` (matched by constraint name, not only SQLSTATE), and `*AlreadyPairedError` carrying the current name.
- `List(ctx, venueID) ([]Lamp, error)` returns the venue's lamps ordered by `name, id`, and an empty slice when there are none.

#### 3. Lamp registration

**File**: `internal/lamp/register.go`

**Intent**: Create unpaired lamps as the operator role, following the `auth.CreateOwner` pattern.

**Contract**: Registers `n` lamps in one transaction, so either all exist or none do. Retries a code collision up to 5 times per lamp. Returns codes and raw secrets to the caller and never logs them.

#### 4. Operator command

**File**: `cmd/server/lamp_cli.go`, `cmd/server/main.go`

**Intent**: Add `faro lamp create [--count N] [--base-url URL]`, modelled on `owner_cli.go`.

**Contract**:

- Uses `MIGRATION_DATABASE_URL`. `--count` defaults to 1 and accepts 1–100.
- The link is `<base>/pair#XXXX-XXXX`. The base is `--base-url`, else `PUBLIC_ORIGIN`; with neither, no link is printed. The value is validated like `PUBLIC_ORIGIN`.
- Output goes to stdout only after the commit, with a note that secrets are shown once.
- Errors never contain the DSN, codes or secrets. Update the usage text in `main.go`.

### Success Criteria:

#### Automated Verification:

- Unit tests cover code normalization, formatting, secret hashing, and name and description limits: `make test-short`
- Service, registration and CLI integration tests pass, including rollback of a failed batch: `make test`
- Linting passes: `make lint`

#### Manual Verification:

- `go run ./cmd/server lamp create --count 3 --base-url http://localhost:5173` against the dev database prints three codes, links and secrets that are easy to copy

**Implementation Note**: After this phase and its automated checks pass, pause for manual confirmation before the next phase.

---

## Phase 3: Lamp API & Failed-Attempt Limit

### Overview

Expose listing and pairing to signed-in owners with stable error codes and guessing protection.

### Changes Required:

#### 1. Failed-attempt limiter

**File**: `internal/auth/ratelimit.go`

**Intent**: Add a single-key limiter on top of the existing `bucketLRU`, without changing `LoginLimiter`.

**Contract**: `AttemptLimiter` holds its own `sync.Mutex` around `bucketLRU` and exposes `Reserve(key) (allowed bool, retryAfter time.Duration)` and `Refund(key)`. `Refund(key)` performs a lookup-only check (`entries[key]`, no-op if evicted, never calling `getOrCreate`), refills the bucket up to `now`, and caps `tokens + 1` at the burst. Defaults: burst 10, one token per 30 seconds, 4096 entries, injectable clock.

#### 2. Handlers and routes

**File**: `internal/httpapi/lamp_handlers.go`, `internal/httpapi/owner_api.go`, `internal/httpapi/json.go`, `cmd/server/main.go`

**Intent**: Add the two routes with S-01's middleware chain and wire the new dependencies.

**Contract**:

- `errorResponse` gains optional `code` and `lamp_name` fields, omitted when empty. Existing responses stay the same.
- `OwnerAPIConfig` gains the required `Lamps` and `PairingLimiter`; a nil value panics at start-up, like the others.
- `GET /api/v1/lamps` (session required) returns `200 {"lamps": [...]}`, with `[]` when empty, or `404` with `code: "venue_not_found"` when the owner has no venue yet (matching `GET /api/v1/venue` and `POST /api/v1/lamps/pair`).
- `POST /api/v1/lamps/pair` (same origin and session required) takes `{"pairing_code", "name", "description"}` and returns `201` with the lamp.
- A lamp is `{"id", "name", "description", "pairing_code", "paired_at"}`. The code is formatted `XXXX-XXXX` and `description` is `""` when absent.
- The server accepts codes only. The UI extracts codes from links.
- The limiter key is the owner id. Validation runs before the limiter, so malformed input costs nothing.

| Case | Status | `code` | Costs an attempt |
| --- | --- | --- | --- |
| Malformed code, name or description | 400 | `invalid_pairing_code`, `invalid_name`, `invalid_description` | no |
| Owner has no venue | 404 | `venue_not_found` | no |
| Unknown code | 404 | `unknown_pairing_code` | yes |
| Lamp in another venue | 409 | `lamp_paired_elsewhere` | yes |
| Lamp already in this venue | 409 | `lamp_already_paired`, with `lamp_name` | no |
| Table name taken | 409 | `lamp_name_taken` | no |
| Too many failed attempts | 429 with `Retry-After` | `too_many_attempts` | – |

#### 3. API tests

**File**: `internal/httpapi/lamp_api_test.go`, `internal/httpapi/owner_api_test.go`, `internal/httpapi/spa_test.go`, `internal/auth/ratelimit_test.go`

**Intent**: Prove isolation and the limit over HTTP with two real owners, reusing `apiTestHarness`, and wire the new required `OwnerAPIConfig` fields into existing test harnesses (`owner_api_test.go`, `spa_test.go`).

**Contract**: Tests cover:

- Every row of the table above, plus `401` without a session and `403` for a cross-origin request.
- Owner B cannot pair or list owner A's lamp, and the `lamp_paired_elsewhere` body contains neither A's venue nor A's table name.
- No response contains the device secret or its hash.
- The eleventh failed guess gets `429`, even when guesses are sent in parallel. A valid code is also rejected until a token refills. Another owner is unaffected.
- Pairing 15 lamps in a row is never limited.
- Request logs contain neither pairing codes nor table names.

### Success Criteria:

#### Automated Verification:

- API, limiter and isolation tests pass with the race detector: `make test`
- Linting passes: `make lint`

#### Manual Verification:

- Pairing a lamp created with the CLI through the running server returns `201`, and repeating the request returns `409` with the current table name

**Implementation Note**: After this phase and its automated checks pass, pause for manual confirmation before the next phase.

---

## Phase 4: Lamps Screen, Pairing Link & Documentation

### Overview

Give the owner the lamp list, the pairing dialog and a link that survives sign-in and onboarding.

### Changes Required:

#### 1. API client and code parsing

**File**: `web/src/api/client.ts`, `web/src/lamps/pairingCode.ts`

**Intent**: Call the new routes and accept both a link and a raw code in one input.

**Contract**: `ApiError` gains optional `code` and `lampName`. The parser takes the fragment of a pasted link, whatever its host, because the service will move to its own domain. It applies the same normalization as the server and returns `XXXX-XXXX` or `null`.

#### 2. Pairing link flow

**File**: `web/src/App.tsx`, `web/src/pages/PairPage.tsx`, `web/src/pages/LoginPage.tsx`, `web/src/pages/AppPage.tsx`

**Intent**: Open the dialog with the code filled in, whether the owner is signed in, signed out or has no venue yet.

**Contract**:

- `/pair` sits inside `OwnerRoutes`. It reads the fragment and replaces the history entry with `/app`, carrying the code in React Router state. The code therefore leaves the address bar.
- Redirects between `/app` and `/login`, including one caused by an expired session, preserve that state. Creating a venue preserves it too.
- Closing the dialog, a successful pairing and signing out clear it, so the next user of the browser does not see it. Because `AuthProvider.logout()` sets `status = "unauthenticated"` before `handleSignOut` calls `navigate("/login")`, `AppPage` must clear or suppress forwarding `location.state` while signing out so `<Navigate to="/login" replace />` never leaks a pending code.
- A link with a missing or malformed code opens the dialog with an explanation and an empty code field.

#### 3. Lamp list and pairing dialog

**File**: `web/src/lamps/LampsSection.tsx`, `web/src/lamps/PairLampDialog.tsx`, `web/src/pages/AppPage.tsx`, `web/src/i18n/I18nProvider.tsx`, `web/src/i18n/messages.ts`, `web/src/test/setup.ts`, `web/src/App.test.tsx`

**Intent**: Replace the "Lamp pairing is coming next" text with the working lamp list.

**Contract**:

- The list has loading, error with retry, and empty states. Each row shows name, description and pairing code in monospace.
- Sorting is done in the browser with `Intl.Collator(locale, { numeric: true, sensitivity: "base" })`, with the lamp id as tiebreak. A newly paired lamp is highlighted, because it may land in the middle of the list.
- The dialog uses the native `<dialog>` element for focus trapping and Escape. jsdom lacks `showModal`, so the test setup adds a small stub.
- Fields: code or link, table name, optional description. A hint asks the owner to check the name, because it cannot be changed yet.
- Every API `code` has its own EN and PL message, and `lamp_already_paired` names the table (extend `useI18n().t` in `I18nProvider.tsx` with parameter interpolation). The form keeps its values after an error. Update existing S-01 console assertions and sequential `fetch` mocks in `App.test.tsx` for the new `GET /api/v1/lamps` call.
- An HTTP `401` from `GET /api/v1/lamps` or `POST /api/v1/lamps/pair` calls `refresh()` (matching venue creation) so an expired session redirects to `/login` with any pending pairing code preserved.
- `lamp_already_paired` also refreshes the list. This covers a pairing that succeeded while its response was lost.
- Controls are at least 44 px high and use the existing colour tokens.

#### 4. Documentation

**File**: `AGENTS.md`, `CLAUDE.md`, `docs/runbook.md`, `context/foundation/architecture.md`, `context/foundation/design.md`

**Intent**: Record the command and the decisions made in this plan.

**Contract**:

- `AGENTS.md` and `CLAUDE.md`: project state, `internal/lamp/`, `faro lamp create`, and where the `app_migrator` DSN is used.
- `docs/runbook.md`: how to create lamps, and that lost device secrets cannot be recovered.
- `architecture.md`: code format, the failed-attempt limit, unique table names, and column-level grants.
- `design.md` §4.2: natural ordering, the specific error cases, and that status and actions arrive in S-03 and S-05.

### Success Criteria:

#### Automated Verification:

- Type checking passes: `make web-typecheck`
- Frontend tests cover link and code parsing, sorting, every error message, the link opened signed in, signed out and without a venue, signing out with a pending code (no leak to `/login`), and `401` session expiry during lamp requests: `make web-test`
- Full build embeds the SPA: `make build`
- Full Go suite and linting pass: `make test` and `make lint`

#### Manual Verification:

- A link from the CLI, opened signed out by a new owner, leads through sign-in and venue creation to the filled-in dialog, and the lamp appears in the list
- A second owner using the same code sees that the lamp belongs to another venue, with no details about it
- The dialog and list work on a phone and a tablet, in EN and PL and in both themes

**Implementation Note**: After this phase and its automated checks pass, pause for manual confirmation. Merging to `main` migrates Neon and deploys to production.

---

## Testing Strategy

### Unit Tests:

- Code normalization: lower case, hyphens, spaces, `O`/`I`/`L`, wrong length, `U`
- Names: 40 and 41 code points, Polish letters, composed and decomposed `ó`, repeated spaces, control characters (including `\t`, `\n`, `\r`)
- Limiter: refill, refund cap, separate keys, parallel reservations

### Integration Tests:

- Concurrent pairing of one lamp by two venues, and of two lamps under one name in one venue
- The complete HTTP flow for two owners, from lamp creation to the list

### Manual Testing Steps:

1. Create an owner and three lamps with the CLI.
2. Open a pairing link in a private window, sign in, create a venue and pair the lamp as `Stolik 10`.
3. Pair the other lamps as `Stolik 2` and `Bar`, one by typing the code. Check the order: `Bar`, `Stolik 2`, `Stolik 10`.
4. Try a taken name in different letter case, your own lamp again, and an unknown code.
5. Sign in as a second owner and try a code that is already used.

## Performance Considerations

A venue has tens of lamps, so the list needs no pagination. The unique index on `(venue_id, …)` also serves the list query. The slice adds no polling or background queries, so Neon can still suspend.

## Migration Notes

`00005` only adds objects and contains no backfill. Rolling back the binary is safe, because the previous version ignores the new table. The `Down` section deletes all lamps and is meant for development and tests only.

## References

- Roadmap slice: `context/foundation/roadmap.md` (S-02)
- Requirements: `context/foundation/prd.md` (US-01, FR-004)
- Data model and roles: `context/foundation/architecture.md` §3, §5, §6
- Function and policy pattern: `migrations/00004_owners_and_sessions.sql`
- CLI pattern: `cmd/server/owner_cli.go`
- HTTP isolation test pattern: `internal/httpapi/owner_api_test.go`

## Progress

> Convention: `- [ ]` pending, `- [x]` done. Append ` — <commit sha>` when a step lands. Do not rename step titles. See `references/progress-format.md`.

### Phase 1: Lamp Schema, Pairing Functions & Isolation Tests

#### Automated

- [x] 1.1 Migration applies to the dev database — d6e3dab
- [x] 1.2 Lamp isolation, catalog and round-trip tests pass — d6e3dab
- [x] 1.3 Managed-Postgres path passes — d6e3dab
- [x] 1.4 Linting passes — d6e3dab

#### Manual

- [x] 1.5 Review confirms the only new SECURITY DEFINER functions and their returned columns — d6e3dab

### Phase 2: Lamp Domain Package & Operator CLI

#### Automated

- [x] 2.1 Unit tests cover code normalization, formatting, secret hashing, and name and description limits — 75ddf49
- [x] 2.2 Service, registration and CLI integration tests pass, including rollback of a failed batch — 75ddf49
- [x] 2.3 Linting passes — 75ddf49

#### Manual

- [x] 2.4 CLI prints three codes, links and secrets that are easy to copy — 75ddf49

### Phase 3: Lamp API & Failed-Attempt Limit

#### Automated

- [x] 3.1 API, limiter and isolation tests pass with the race detector — eec60a5
- [x] 3.2 Linting passes — eec60a5

#### Manual

- [x] 3.3 Pairing through the running server returns 201, and repeating it returns 409 with the current table name — eec60a5

### Phase 4: Lamps Screen, Pairing Link & Documentation

#### Automated

- [x] 4.1 Type checking passes — 85b3130
- [x] 4.2 Frontend tests cover parsing, sorting, error messages and the three link scenarios — 85b3130
- [x] 4.3 Full build embeds the SPA — 85b3130
- [x] 4.4 Full Go suite and linting pass — 85b3130

#### Manual

- [x] 4.5 New owner goes from a signed-out link to a paired lamp in the list — 85b3130
- [x] 4.6 Second owner sees that the lamp belongs to another venue, with no details — 85b3130
- [x] 4.7 Dialog and list work on phone and tablet, in EN and PL and in both themes — 85b3130
