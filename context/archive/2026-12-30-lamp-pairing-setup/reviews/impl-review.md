<!-- IMPL-REVIEW-REPORT -->
# Implementation Review: Lamp Pairing via Code and Table Assignment (S-02)

- **Plan**: context/changes/lamp-pairing-setup/plan.md
- **Scope**: Phases 1-4 of 4 (`origin/main...464d41d`)
- **Date**: 2026-12-30
- **Verdict**: NEEDS ATTENTION
- **Findings**: 0 critical, 3 warnings, 2 observations

## Verdicts

| Dimension | Verdict |
|-----------|---------|
| Plan Adherence | PASS |
| Scope Discipline | PASS |
| Safety & Quality | WARNING |
| Architecture | PASS |
| Pattern Consistency | PASS |
| Success Criteria | FAIL |

## Success criteria evidence

- PASS: `make migrate`, `make lint`, `make test-short`, `make test` (`-race`, uncached), `make test-managed`, `make web-typecheck`.
- PASS: production frontend and Go builds, run into a temporary directory instead of `make build`, so the running `bin/faro` was not replaced.
- UNSTABLE: `make web-test` failed on its first run, then passed 12 of 12 repeats. Under CPU load `App.test.tsx` failed 2 of 8 runs. See F1.
- Manual rows 1.5, 2.4, 3.3 and 4.5-4.7 are checked. The user confirmed 2.4, 3.3 and the phase 4 checks in conversation.

## Verification after fixes

`make lint`, `make test` (`-race`, uncached), `make web-typecheck` and `make web-test` (23 tests) pass. The verdicts above describe the state before the fixes.

## Findings

### F1 — Frontend tests fail intermittently and can block a deploy

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Success Criteria
- **Location**: web/src/lamps/PairLampDialog.tsx:47-63; web/src/App.test.tsx:470
- **Detail**: The effect opens the dialog with `showModal()` while the prefilled code and the invalid-link message are still queued state updates. A test that finds the open dialog can read it before React renders them. Two tests failed this way: "opens dialog with an explanation..." and "redirects to /login and preserves pending pairing code...". CI runs this suite on every push to `main`, so a random failure stops a production deploy.
- **Fix**: Move the form into a child component that is mounted only while the dialog is open and takes its initial values from props through `useState`. The dialog then never opens with stale content, so the tests need no extra waiting.
- **Decision**: FIXED (form mounts only while the dialog is open; 0 of 15 full runs failed under CPU load, compared with 2 of 8 before)

### F2 — Pairing can hide lamps from the list

- **Severity**: ⚠️ WARNING
- **Impact**: 🔎 MEDIUM — real tradeoff; pause to reason through it
- **Dimension**: Safety & Quality
- **Location**: web/src/lamps/LampsSection.tsx:30-42, 75-89
- **Detail**: Both cases were reproduced with temporary tests. (a) If the first list request fails and the owner then pairs a lamp, `handlePaired` sets the status to `ready` with only the new lamp. The error and its retry button disappear, and all other lamps look gone. (b) If the first list request is still running when pairing finishes, its older response overwrites the list and the new lamp disappears. The link flow opens the dialog immediately, and Neon may be waking from sleep, so slow or failed first requests are realistic. No data is lost; a reload shows the full list.
- **Fix**: After a successful pairing, reload the list from the server, and ignore responses from requests that started earlier. Add both cases as regression tests.
  - Strength: The server stays the only source of the list, and one mechanism covers both cases.
  - Tradeoff: One extra small request per pairing.
  - Confidence: HIGH — both failures are reproduced.
  - Blind spot: None significant.
- **Decision**: FIXED (list reloads after pairing, only the newest request may change it, and a partial list is never shown; three regression tests)

### F3 — Pressing Escape twice while pairing can disable the "Pair lamp" button

- **Severity**: ⚠️ WARNING
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: web/src/lamps/PairLampDialog.tsx:155-160
- **Detail**: While a request is running, `onCancel` calls `preventDefault()` to keep the dialog open. Chrome allows that only once: a second Escape sends a `cancel` event that cannot be prevented and closes the dialog (confirmed in headless Chrome). React still considers the dialog open. If the request then fails, the owner sees no error, and "Pair lamp" does nothing until the page is reloaded (reproduced with a temporary test that closes the dialog natively).
- **Fix**: Call `onClose()` when the `cancel` event is not cancelable, and also from the dialog's `close` event, so React state always follows the real dialog. Add a regression test.
- **Decision**: FIXED (state follows non-cancelable `cancel` and native `close`; regression test, and confirmed with the built app in headless Chrome)

### F4 — The dialog opens with focus on the close button

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: web/src/lamps/PairLampDialog.tsx:57-59, 181-194
- **Detail**: `showModal()` focuses the first focusable element, which is the ✕ button. An owner who opens a link and presses Enter closes the dialog and loses the code. Keyboard users must tab to the first field.
- **Fix**: After opening, focus the table name when the code is prefilled, otherwise the code field.
- **Decision**: FIXED (focus goes to the table name when the code is prefilled, otherwise to the code field; regression test, confirmed in headless Chrome)

### F5 — Invisible characters bypass the duplicate-name check

- **Severity**: 💡 OBSERVATION
- **Impact**: 🏃 LOW — quick decision; fix is obvious and narrowly scoped
- **Dimension**: Safety & Quality
- **Location**: internal/lamp/service.go:76-87
- **Detail**: `unicode.IsControl` does not cover invisible format characters such as the zero-width space, which can arrive with pasted text. `Stolik 5` followed by U+200B is accepted as a different name, and U+200B alone is accepted as a name. The bar would then show two identical tables or a blank one, which the plan set out to prevent. The plan specified `IsControl`, so this is a gap in the plan, not a deviation.
- **Fix**: Remove Unicode format characters (`unicode.Cf`) except the zero-width joiner used in emoji before validating names and descriptions, and reject a name with nothing visible left. Add unit tests.
- **Decision**: FIXED (invisible format characters are removed, joiners are kept only inside emoji; the form does the same before its length check; plan and architecture updated)
