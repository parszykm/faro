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

## Why this stack

Faro requires a multi-tenant backend that ingests clicks from simulated and future battery-powered ESP32-C3-MINI-1 lamps, isolates up to 10,000 venues, and streams live FIFO queue updates (< 2 s p95) to bar tablets while leaving room for richer device networking later. Go (standard library) is the recommended default for `(web, go)`, clears all four agent-friendly criteria, and compiles to a single low-memory binary that handles thousands of concurrent realtime connections and burst traffic at low marginal cost per venue—while pairing cleanly with a lightweight JS/TS frontend layer for the bar tablet and owner UI. Auth and realtime are not pre-bundled in the minimal Go starter and will be wired explicitly (venue-scoped sessions plus SSE/WebSocket over `net/http`) alongside PostgreSQL. Fly.io (`fly`) was chosen over self-hosting to eliminate server administration during the 3-week after-hours MVP while retaining full support for long-lived connections and future IoT protocols (with an easy Dockerfile migration path to self-host later), backed by GitHub Actions with auto-deploy on merge.
