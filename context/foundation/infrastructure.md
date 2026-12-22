---
project: faro
researched_at: 2026-12-15
updated: 2026-12-22
recommended_platform: Fly.io
runner_up: Railway
context_type: mvp
tech_stack:
  language: Go
  framework: Go standard library (net/http) + embedded React/Vite/TypeScript SPA
  runtime: Single Go binary (Docker) + PostgreSQL
---

## Recommendation

**Deploy on Fly.io (with an external EU managed PostgreSQL database: a free tier while building the MVP, a paid plan before the first real restaurant, and an explicit Dockerfile portability path to self-hosted VPS such as Hetzner at scale).**

Fly.io is the lowest-cost always-on container PaaS for Faro's single Go binary (`~$2.19/month` for a continuous `shared-cpu-1x` 256 MB Machine, covered by Fly.io's `$5/month` usage allowance once a payment card is added), while preserving full native support for persistent Server-Sent Events (SSE) streams and European single-region hosting (`fra` Frankfurt or `waw` Warsaw). Because Faro prioritizes minimizing MVP monthly cost, requires persistent SSE connections, accepts external managed PostgreSQL providers (see Database Plan by Stage), and needs zero server administration during a 3-week after-hours build, Fly.io edges out Railway (`$5/month` minimum Hobby tier for always-on) and Render (`$7/month` Starter tier + 100-minute HTTP/SSE cap).

### Database Plan by Stage

Prices and limits checked 2026-12-22.

| Stage | Database | Cost / month | Limits that matter |
|---|---|---|---|
| MVP with simulated lamps | Neon Free (Frankfurt) | $0 | 100 CU-hours per project, about 400 h at 0.25 CU; sleeps after 5 min idle, cannot be disabled; 6 h restore window |
| Pilot (first real restaurants) | Neon Launch, 0.25 CU, scale-to-zero off | ~$19 + storage | Restore window up to 7 days |
| Pilot, cheaper alternative | Fly Managed Postgres Developer | $4 | 256 MB per node, 20 connections, 1 day of backups; pauses only without open connections, so requires `MinConns >= 1`; support for our three-role model unverified |
| Paying customers | Neon Launch or Supabase Pro | from ~$19 / $25 | Re-evaluate backup and support needs |

- **A free tier must never serve a live restaurant.** Always-on use needs about 182 CU-hours a month, so Neon Free would suspend the database mid-month. Supabase Free pauses after a week of inactivity and has no backups.
- **Neon is conditional on the role check in F-02:** the provider must support `app_migrator`, `app_user`, and `app_definer` as designed.
- Expected total: near $0–3 while building the MVP, about $20–25 during a pilot.

## Platform Comparison

Hard filters applied first: Faro requires an **always-on native Go binary** and **persistent SSE connections** (`< 2 s` p95 live bar queue). Platforms without native long-lived Go container support or with ephemeral serverless timeouts that break SSE were dropped prior to shortlisting.

| Platform | CLI-first | Managed / Serverless | Agent-readable docs | Stable deploy API | MCP / Integration | Hard Filter | Total |
|---|---|---|---|---|---|---|---|
| **Fly.io** | Pass | Pass | Pass | Pass | Partial *(beta MCP; mature GH Actions)* | Pass | **4.5 / 5** |
| **Railway** | Pass | Pass | Pass | Pass | Pass | Pass | **5 / 5** |
| **Render** | Partial | Pass | Pass | Pass | Pass | Pass | **4.5 / 5** |
| **Cloudflare Workers + Pages** | Pass | Pass | Pass | Pass | Pass | Fail *(Go via Wasm only; Containers require JS Worker/DO wrapper)* | Dropped |
| **Vercel** | Pass | Pass | Pass | Pass | Partial *(beta MCP)* | Fail *(Serverless function timeouts break persistent SSE)* | Dropped |
| **Netlify** | Pass | Pass | Pass | Pass | Pass | Fail *(Ephemeral Go Lambda 60s cap; Netlify Server is Node.js only)* | Dropped |

- **Fly.io:** Native Dockerfile / single Go binary execution on managed micro-VMs (Fly Machines) with EU regions (`waw`, `fra`). Full CLI lifecycle (`flyctl`), `docs.fly.io/llms.txt`, and pay-per-second billing (`~$2.19/month` for 1 always-on 256 MB Machine, `$5/month` usage credit after adding a card). Official `fly mcp` server exists in CLI (status: beta / rapidly evolving as of 2026-12-15); GitHub Actions integration (`superfly/flyctl-actions`) is GA and battle-tested.
- **Railway:** Excellent developer experience, container-native Go support, EU region, indefinite SSE/WebSocket support, `docs.railway.com/llms.txt`, and first-party Railway MCP (`mcp.railway.com`, `railway mcp`, GA as of 2026-12-15). Free tier (`$0`, `$5` credit) sleeps services after 5–10 minutes of inactivity, so always-on restaurant service requires the Hobby plan (`$5/month` floor + metered compute/egress).
- **Render:** Native Go/Docker container hosting in Frankfurt (EU), `render.com/llms.txt` + `.md` docs, Blueprints (`render.yaml`), instant dashboard/API rollbacks, and official Render MCP (`mcp.render.com/mcp`, GA as of 2026-12-15). Free tier spins down after 15 minutes; always-on Starter costs `$7/month` fixed (512 MB RAM), free Postgres expires after 30 days (paid starts at `$6/month`), and HTTP/SSE responses cap at 100 minutes before reconnect.
- **Cloudflare Workers + Pages (Dropped):** Best-in-class edge tooling (`wrangler`, `llms.txt`, official MCP), but Go is supported on Workers only via WebAssembly (no native `net/http` long-lived process with `pgxpool`), and Cloudflare Containers require a JS/TS Worker + Durable Objects wrapper—contradicting Faro's pure-Go backend choice.
- **Vercel (Dropped):** Supports Go serverless functions (`vercel_runtime`), `llms.txt`, and remote MCP (beta as of 2026-12-15), but SSE and WebSockets (public beta as of 2026-12-15) are strictly bound by serverless function maximum duration limits rather than an always-on Go server.
- **Netlify (Dropped):** Go functions run as ephemeral AWS Lambdas (60 s synchronous timeout; infinite SSE streams fail with timeout / 502). Persistent connections require Netlify Server, which targets Node.js frameworks rather than native Go binaries and caps concurrency.

*Note on raw VPS (e.g., Hetzner Cloud at `~€4–5/month`):* Evaluated as a post-MVP scale alternative rather than MVP primary because raw Linux administration (OS patching, firewall hardening, TLS setup, off-host PostgreSQL backups, and SSH-only agent ops) increases operational risk during a 3-week MVP. Because Faro ships as a standard single-binary Go `Dockerfile` + PostgreSQL, migrating from Fly.io to a Hetzner VPS later requires no application rewrite.

### Shortlisted Platforms

#### 1. Fly.io (Recommended)

Fly.io wins on the exact intersection of Faro's constraints: native single-binary Go Docker containers, lowest always-on MVP cost (`$0–$2.19/month` compute in EU), native SSE and future TCP/MQTT protocol capability, strong CLI-first ergonomics (`flyctl`), and `llms.txt` docs. Pairing Fly.io (`fra`) with a free EU PostgreSQL tier keeps hosting near `$0–$3/month` while the MVP uses simulated lamps. A pilot with real restaurants needs a paid database, about `$20–$25/month` in total.

#### 2. Railway

Railway scores highest on pure developer experience and AI-agent integration (GA MCP server, seamless CLI, private networking, instant rollbacks, and indefinite SSE streams). It ranks second strictly because cost minimization is the top MVP priority: Railway's free tier sleeps services after 5–10 minutes of inactivity, forcing a `$5/month` Hobby baseline (plus metered RAM/CPU if co-locating Postgres) versus Fly.io's lower single-machine footprint.

#### 3. Render

Render offers predictable flat pricing, clean declarative `render.yaml` Blueprints, an official MCP server, and strong rollback ergonomics. It ranks third because its always-on compute entry price (`$7/month` Starter) is the highest of the three survivors, its free PostgreSQL tier expires after 30 days, and its 100-minute HTTP/SSE cap adds unnecessary forced reconnect churn compared to Fly.io and Railway.

## Anti-Bias Cross-Check: Fly.io

### Devil's Advocate — Weaknesses

1. **60-second Fly Proxy idle timeout silently severs SSE streams:** Fly Proxy drops idle HTTP connections after ~60 seconds without bytes on the wire. Without a periodic SSE heartbeat (a named `ping` event every 15 seconds) from the Go handler, bar tablets will silently freeze during quiet periods.
2. **Managed Postgres (MPG) pricing cliff and legacy Postgres confusion:** Older guides recommend unmanaged `fly postgres create`, which Fly.io has deprecated for production in favor of Managed Postgres (`*.flympg.net`). MPG's `$4/month` Developer tier pauses when no client is connected (15–25 s to wake) and keeps backups for only 1 day, while the next plan jumps to `$38/month` plus storage—making an external EU managed PostgreSQL provider the better default.
3. **No single `fly rollback` CLI subcommand and non-reversible DB migrations:** Rolling back requires finding a prior release image via `fly releases` and running `fly deploy --image <image-ref>`. Automated health-check rollbacks revert the container only—never PostgreSQL schema or RLS migrations.
4. **Single-machine SPOF and a deploy gap:** Running 1 Fly Machine keeps cost minimal (`~$2.19/month`), but the default `rolling` strategy takes the Machine down before replacing it, so every deploy causes a short outage: lamp calls fail and SSE streams drop. Lamps must retry and bar clients must reconnect even after a `502`. `bluegreen` avoids the gap but briefly runs two Machines, which the in-memory `EventBroker` does not support.
5. **Card required up front and `fly launch` default traps:** Even the `$5/month` usage allowance requires a payment card, and `fly launch` defaults to creating 2 Machines with `auto_stop_machines = 'stop'`—forgetting to edit `fly.toml` causes either unexpected cold-start latency on lamp clicks or 2x compute cost.

### Pre-Mortem — How This Could Fail

Six months after launching Faro's Go backend on Fly.io, Friday evening dinner service broke across 40 pilot restaurants simultaneously. Two quiet configuration mistakes compounded into an outage. First, the default `fly launch` settings remained in `fly.toml`: `auto_stop_machines` repeatedly put the lone Machine to sleep during quiet afternoon hours, causing early evening lamp calls to time out on cold boot. After disabling auto-stop, the team missed Fly Proxy's 60-second idle timeout on SSE—because no heartbeat comment was emitted by the Go server, bar tablets silently stopped receiving updates during slow gaps without showing an error. Second, to avoid MPG's `$38/month` production jump, the developer followed an outdated blog post and spun up unmanaged legacy `fly postgres` on a single volume without verified off-host backups; a host disk incident knocked every venue's lamp pairings offline for four hours. During frantic recovery, a bad SQL migration broke startup and without a rehearsed `fly deploy --image` procedure or tuned `pgxpool` idle timeouts, Friday night was lost to infrastructure triage.

### Unknown Unknowns

- **`fly launch` defaults conflict with always-on SSE:** Out of the box, `fly launch` provisions 2 Machines (high availability) and sets `auto_stop_machines = 'stop'`. For a cost-minimized always-on MVP, you must explicitly configure `auto_stop_machines = 'off'` and `min_machines_running = 1` (and scale to 1 Machine via `fly scale count 1`).
- **`pgxpool` stale connection errors over proxies:** Both Fly's internal networking and external managed Postgres poolers (e.g., Neon/Supabase PgBouncer) terminate idle TCP connections around ~60 seconds. Go's `pgxpool.Config` must set `MaxConnIdleTime` (e.g., `45s`) and `MaxConnLifetime` (e.g., `10m`) to prevent random `unexpected EOF` errors.
- **Dedicated IPv4 surcharge (`$2/month`):** Shared IPv4 is free for standard HTTP/HTTPS on ports 80/443 (sufficient for Faro's HTTPS POST + SSE), but exposing a custom non-HTTP port later (such as MQTT on port `8883`) requires allocating a dedicated IPv4 at `$2/month`.
- **Cross-region latency multiplier on RLS transactions:** Every `WithVenue` RLS transaction executes multiple round trips (`BEGIN` + `set_config` + query + `COMMIT`). If using an external managed Postgres in Frankfurt (`eu-central-1`), deploy Fly.io in `fra` (Frankfurt) rather than `waw` (Warsaw) to keep DB round trips under a few milliseconds.
- **`fly mcp` is still beta / fast-moving:** Rely on `flyctl` CLI commands and official GitHub Actions (`superfly/flyctl-actions`) as the stable automation contract rather than depending solely on `fly mcp`.

## Operational Story

- **Preview deploys**: Create a dedicated staging Fly app (e.g., `faro-staging`) or ephemeral per-PR apps via GitHub Actions (`flyctl deploy --app faro-pr-<N>`), gated behind non-production secrets and disabled for untrusted fork PRs.
- **Secrets**: Stored encrypted in Fly.io's per-app secret vault via `fly secrets set DATABASE_URL=...` (and `FLY_API_TOKEN` in GitHub Actions Secrets for CI); secrets are write-only (never readable in plaintext via CLI/UI) and rotated by running `fly secrets set` (triggers a controlled rolling Machine restart).
- **Migrations**: Run `faro migrate` as a separate GitHub Actions step before the deploy. `MIGRATION_DATABASE_URL` lives only in GitHub Actions secrets, never in the Fly app: a compromised server holding `app_migrator` credentials could bypass RLS. Do not use Fly's `release_command`, which would need that secret in the app.
- **Deploy window**: Auto-deploy on merge is fine while lamps are simulated. From the first pilot restaurant on, deploy only outside service hours, behind a manual approval.
- **Rollback**: List releases with `fly releases --app faro`, then redeploy the prior known-good image with `fly deploy --app faro --image <previous-image-ref>` (~30–60 s revert). Database migrations do not roll back automatically—use backward-compatible expand/contract SQL migrations so older Go binaries remain compatible.
- **Approval**: Human approval required before promoting breaking DB migrations, rotating primary signing/device secrets, modifying RLS policies, or deleting/scaling down the production database; AI agents may run read-only diagnostics (`fly status`, `fly logs`, `fly releases`), local tests, and PR checks unattended.
- **Logs**: Read-only runtime log inspection via `fly logs --app faro --no-tail` (snapshot) or `fly logs --app faro` (live stream), and deployment health via `fly status --app faro` and `fly machine list --app faro`.

## Risk Register

| Risk | Source | Likelihood | Impact | Mitigation |
|---|---|---|---|---|
| Fly Proxy silently drops idle SSE streams after 60 s, freezing bar tablets | Devil's advocate / Research finding | H | H | Emit a named SSE `ping` event every 15 s in the Go handler; client watchdog reopens the stream after 45 s of silence; full queue sent on every connect |
| `EventSource` stops retrying after a non-200 response (e.g., `502` during deploy) | Architecture review 2026-12-22 | H | H | Client recreates the stream itself with backoff (`architecture.md` §7); test it against a forced `502` in F-02 and S-03 |
| Free-tier CU-hours run out and the database is suspended mid-month | Architecture review 2026-12-22 | H | H | Free tier only with simulated lamps; paid plan before the first real restaurant; no frequent background queries |
| Managed Postgres rejects the three-role bootstrap (`ALTER ROLE ... NOSUPERUSER` requires a superuser) | Architecture review 2026-12-22 | H | H | Verify on Neon first in F-02 and write a provider variant of `roles.sql`; change provider if the role model cannot be kept |
| `fly launch` leaves `auto_stop_machines = 'stop'` or 2 Machines running | Unknown unknowns / Pre-mortem | H | M | Explicitly commit `auto_stop_machines = 'off'`, `min_machines_running = 1` in `fly.toml`, and verify `fly scale count 1 --app faro` after initial launch |
| Fly Managed Postgres pricing cliff (`$4` sleeping -> `$38+/mo` always-on) or risky legacy unmanaged `fly postgres` | Devil's advocate / Pre-mortem | M | H | Do not use legacy `fly postgres`; use an external EU managed PostgreSQL in Frankfurt (see Database Plan by Stage) and place Fly app in `fra` |
| `pgxpool` stale TCP connections severed by proxy cause random `unexpected EOF` errors | Unknown unknowns | M | M | Configure `pgxpool` with `MaxConnIdleTime = 45s`, `MaxConnLifetime = 10m`, and `HealthCheckPeriod = 30s` |
| No one-command `fly rollback` and irreversible SQL migrations | Devil's advocate / Pre-mortem | M | H | Document and rehearse `fly releases` + `fly deploy --image <ref>` in README/runbook; write additive, backward-compatible SQL migrations |
| Deploying the single Machine causes a short outage | Architecture review 2026-12-22 | H | M | Lamp retries, client reconnect with full queue, and no deploys during service hours; move `EventBroker` to `LISTEN/NOTIFY` before running 2+ Machines |
| `fly mcp` beta instability breaks agent tooling | Research finding / Unknown unknowns | M | L | Standardize agent and CI operations on GA `flyctl` CLI and `superfly/flyctl-actions` |
| Dedicated IPv4 surcharge (`$2/mo`) if adding non-HTTP ports (e.g., MQTT 8883) later | Unknown unknowns | L | L | Keep v1 hardware on HTTPS POST over port 443 (free shared IPv4); budget `$2/mo` or migrate container to Hetzner VPS if introducing MQTT |

## Getting Started

1. **Install and authenticate `flyctl`:**
   ```bash
   brew install flyctl
   fly auth login
   ```
2. **Initialize the Fly app in EU Frankfurt (`fra`) without deploying yet** (co-located with an EU Frankfurt external PostgreSQL instance, avoiding legacy `fly postgres`):
   ```bash
   fly launch --no-deploy --name faro --region fra
   ```
3. **Configure `fly.toml` for single always-on Go Machine + SSE health check:** ensure `primary_region = "fra"`, `internal_port = 8080`, `auto_stop_machines = "off"`, `auto_start_machines = true`, `min_machines_running = 1`, and an HTTP health check at `/healthz` (`grace_period = "10s"`).
4. **Provision an external EU managed PostgreSQL database (Frankfurt), bootstrap the three roles, run `faro migrate` from outside the app, and set the runtime secret (the `app_user` DSN only):**
   ```bash
   fly secrets set --app faro DATABASE_URL="postgres://..."
   ```
5. **Deploy the single-binary Go + embedded SPA container and verify live logs:**
   ```bash
   fly deploy --app faro --ha=false
   fly status --app faro
   fly logs --app faro --no-tail
   ```

## Out of Scope

The following were not evaluated in this research:
- Docker image configuration (multi-stage Node + Go `Dockerfile` will be authored during scaffolding / implementation)
- CI/CD pipeline setup (GitHub Actions workflow for tests + `fly deploy`)
- Production-scale architecture (multi-region failover, HA clusters, DR, or post-MVP migration runbook to self-hosted Hetzner VPS)
