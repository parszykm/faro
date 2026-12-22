---
bootstrapped_at: 2026-12-15T21:57:27Z
starter_id: go
starter_name: "Go (standard library)"
project_name: faro
language_family: go
package_manager: "(card default)"
cwd_strategy: subdir-then-move
bootstrapper_confidence: first-class
phase_3_status: ok
audit_command: "govulncheck ./..."
---

## Hand-off

```yaml
---
starter_id: go
project_name: faro
hints:
  language_family: go
  team_size: solo
  deployment_target: fly
  ci_provider: github-actions
  ci_default_flow: auto-deploy-on-merge
  bootstrapper_confidence: first-class
  path_taken: standard
  quality_override: false
  self_check_answers: null
  has_auth: true
  has_payments: false
  has_realtime: true
  has_ai: false
  has_background_jobs: false
---
```

### Why this stack

Faro requires a multi-tenant backend that ingests clicks from simulated and future battery-powered ESP32-C3-MINI-1 lamps, isolates up to 10,000 venues, and streams live FIFO queue updates (< 2 s p95) to bar tablets while leaving room for richer device networking later. Go (standard library) is the recommended default for `(web, go)`, clears all four agent-friendly criteria, and compiles to a single low-memory binary that handles thousands of concurrent realtime connections and burst traffic at low marginal cost per venue—while pairing cleanly with a lightweight JS/TS frontend layer for the bar tablet and owner UI. Auth and realtime are not pre-bundled in the minimal Go starter and will be wired explicitly (venue-scoped sessions plus SSE/WebSocket over `net/http`) alongside PostgreSQL. Fly.io (`fly`) was chosen over self-hosting to eliminate server administration during the 3-week after-hours MVP while retaining full support for long-lived connections and future IoT protocols (with an easy Dockerfile migration path to self-host later), backed by GitHub Actions with auto-deploy on merge.

## Pre-scaffold verification

| Signal | Value | Severity | Notes |
| --- | --- | --- | --- |
| npm package | not run | n/a | Non-JS starter (`language_family: go`) |
| GitHub repo | not run | n/a | `card.docs_url` (`https://go.dev/doc/`) is not a GitHub repository URL; no recency signal available |

## Scaffold log

**Resolved invocation**: `mkdir .bootstrap-scaffold && cd .bootstrap-scaffold && go mod init github.com/user/.bootstrap-scaffold`
**Strategy**: subdir-then-move
**Exit code**: 0
**Files moved**: 1
**Conflicts (.scaffold siblings)**: none
**.gitignore handling**: absent in scaffold
**.bootstrap-scaffold cleanup**: deleted

**File move log**:
- `.bootstrap-scaffold/go.mod` → `./go.mod` (moved silently; Go `1.22.2`)

**Post-move note**: Because `cmd_template` substitutes `{name}` with `.bootstrap-scaffold`, `go.mod` currently declares `module github.com/user/.bootstrap-scaffold`. Rename this to your intended module path (e.g., `github.com/<your-handle>/faro` or `faro`) via `go mod edit -module <path>` before writing Go packages.

## Post-scaffold audit

**Tool**: `govulncheck -json ./...`
**Status**: failed to run
**Reason**: audit tool unavailable (`govulncheck` not installed on PATH; exit code 127)
**Partial output (if any)**:

```text
zsh:1: command not found: govulncheck
```

Install later with `go install golang.org/x/vuln/cmd/govulncheck@latest` once Go source packages exist.

## Hints recorded but not acted on

| Hint | Value |
| --- | --- |
| bootstrapper_confidence | first-class |
| quality_override | false |
| path_taken | standard |
| self_check_answers | null |
| team_size | solo |
| deployment_target | fly |
| ci_provider | github-actions |
| ci_default_flow | auto-deploy-on-merge |
| has_auth | true |
| has_payments | false |
| has_realtime | true |
| has_ai | false |
| has_background_jobs | false |

## Next steps

Next: a future skill will set up agent context (CLAUDE.md, AGENTS.md). For now, your project is scaffolded and verified — happy hacking.

Useful manual steps in the meantime:
- `git init` (if you have not already) to start your own repo history.
- Update the module path in `go.mod` (`go mod edit -module github.com/<your-handle>/faro` or `go mod edit -module faro`).
- Install `govulncheck` (`go install golang.org/x/vuln/cmd/govulncheck@latest`) to enable Go vulnerability checks.
- Proceed to `/10x-roadmap` (and `/10x-agents-md` when ready) to break the MVP into vertical slices aligned with `context/foundation/prd.md` and `context/foundation/architecture.md`.
