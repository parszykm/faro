# Deployment and Runtime Health Baseline (F-02) Implementation Plan

## Overview

Put the F-01 binary live on Fly.io (`fra`) against Neon Postgres (Frankfurt) with the three-role isolation model intact, health endpoints, safe structured logs, and automated deploys from `main`. Prove on a real iPad and a real Android device that a live SSE connection recovers by itself from a quiet period, sleep/wake, a deploy, and a forced `502`.

The role model on Neon is a go/no-go check and comes first: if it fails, the database provider changes and the rest of this plan waits.

## Current State Analysis

- `cmd/server/main.go` has `serve` and `migrate`. `serve` pings the database, runs `VerifyRuntimeRole`, then serves an **empty** `ServeMux`. Logging is the default text `slog`.
- `migrations/bootstrap/roles.sql` requires a superuser and sets no passwords.
- CI (`.github/workflows/ci.yml`) runs lint and tests on PRs and `main`. There is no Dockerfile, `fly.toml`, or deploy job.
- The GitHub repo is public. `main` is unprotected; there are no environments or secrets. `flyctl` is not installed locally.

## Desired End State

- A push to `main` runs tests, migrates Neon, deploys to Fly, and checks that the new version is serving and can reach the database. No manual step is involved.
- `https://<app>.fly.dev/healthz` returns `200` with the running commit SHA; `/readyz` returns `200` only when the database answers.
- The Fly app holds only the `app_user` DSN. The migrator DSN exists only in the GitHub `production` environment.
- `make verify-managed` passes against Neon, and CI runs the same bootstrap against a non-superuser admin.
- Recorded evidence shows both tablets meeting the recovery targets, and the rollback procedure has been rehearsed once.

### Key Discoveries:

Role model, simulated on Postgres 17 on 2026-12-22 with a throwaway container:

- `roles.sql:41` fails for any non-superuser: "Only roles with the SUPERUSER attribute may change the SUPERUSER attribute". `NOREPLICATION` fails the same way for an admin without `REPLICATION`.
- Without the `ALTER ROLE` lines, an admin with only `CREATEROLE CREATEDB` can run the bootstrap twice, migrate twice, and apply `internal/dbtest/testdata/fixture.sql` (including `ALTER FUNCTION ... OWNER TO app_definer`).
- `CREATE DATABASE ... OWNER app_migrator` fails with "must be able to SET ROLE" until the admin runs `GRANT app_migrator TO CURRENT_USER`. Revoking it afterwards works.
- Not yet proven on Neon itself. Its docs require plaintext passwords with at least 60 bits of entropy for SQL-created login roles, checked at commit, and support `NOLOGIN` roles.

Platform behaviour (Fly and Neon docs, checked 2026-12-22):

- Fly stops routing to a Machine whose service check fails but does not restart it. With one Machine, requests then block or return `503`.
- Fly's default `kill_timeout` is 5 s, but `cmd/server/main.go:28` allows 15 s for shutdown.
- Neon Free suspends after 5 minutes without queries and has 100 CU-hours a month. A database query on every health check would keep it awake (about 182 CU-hours).

Code:

- `ServeMux` sets `Pattern` on the `*http.Request` it receives, so logging middleware can read the route pattern after the handler returns.
- `ci.yml:12-14` uses `cancel-in-progress: true` for every ref, which would cancel a migration or deploy mid-run once a deploy job exists.

## What We're NOT Doing

- No custom domain. F-02 uses `*.fly.dev`; a project-owned domain is required before any firmware or the first pilot.
- No Fly health check that touches the database, and no alerting or uptime monitoring.
- No automatic rollback. A failed deploy turns the workflow red and a person follows the runbook.
- No `EventBroker`, bar routes, auth, or React SPA (S-01, S-03). The Dockerfile has no Node stage yet.
- No automated tests for the probe page's JavaScript; the S-03 client gets those with its own toolchain.
- No staging or per-PR apps, no paid database plan, no second Machine.
- No docs-only path filter for deploys. Every push to `main` deploys; this is acceptable with simulated lamps.
- No raw paths, query strings, headers, or client IPs in logs.

## Implementation Approach

Keep one role definition. `roles.sql` becomes safe for a non-superuser admin by changing only what has drifted. A small Go command handles what managed Postgres needs on top (passwords, database creation), and CI exercises it before it touches Neon.

Runtime HTTP code goes into `internal/httpapi`, the location `architecture.md` §2 already names. The SSE probe is a separate package so S-03 can delete it in one step.

**Two merges to `main` are required:** after Phase 3 (the deploy job only runs there) and after Phase 4.

## Critical Implementation Details

- **Shutdown order:** `http.Server.Shutdown` waits for active requests, so an open SSE stream would hold it for the full 15 s and make `serve` exit with an error. Streams need their own "server is stopping" signal, triggered through `RegisterOnShutdown`. Do not cancel the server's base context, because that would also abort ordinary in-flight requests.
- **Streaming through middleware:** any `ResponseWriter` wrapper must implement `Unwrap()`, or `http.ResponseController` cannot flush or set write deadlines. If middleware replaces the request with `WithContext`, it must read `Pattern` from the copy it passed on.
- **Connecting during a deploy:** Fly may hold a request open while no Machine is healthy, leaving `EventSource` in `CONNECTING` without an error. The client needs its own connect timeout, or the 10 s target fails.
- **Migration and deploy are separate steps:** a deploy can fail after its migration succeeded, so every migration must work with the previous binary (expand/contract).

## Phase 1: Role Bootstrap and Neon Go/No-Go

### Overview

Make the bootstrap work without superuser rights, prove it in CI, then prove it on Neon.

**Stop condition:** if Neon cannot satisfy a check in this phase, stop. Record the failing check in `change.md` and re-plan the provider. Never weaken the role model to make it pass.

### Changes Required:

#### 1. Adaptive role bootstrap

**Files**: `migrations/bootstrap/roles.sql`, `migrations/migrations.go`

**Intent**: Let one script serve local Docker, CI, and managed providers. It should still correct drift where it can, and fail clearly where it cannot.

**Contract**: Replace the three unconditional `ALTER ROLE` statements with a check of `pg_roles`. Alter only attributes that differ from the model (`SUPERUSER`, `BYPASSRLS`, `CREATEROLE`, `CREATEDB`, `REPLICATION`, `LOGIN`). If the current role may not fix one, raise an exception naming the role and attribute. Creation, membership, and idempotency are unchanged. Update the header and the `BootstrapRoles` doc comments in `migrations/migrations.go`, which currently say a superuser is required.

#### 2. Managed database setup command

**Files**: `cmd/dbsetup/main.go`, `internal/db/bootstrap.go`

**Intent**: One repeatable command that prepares a managed server for `faro migrate`. It is separate from the `faro` binary, so no admin code ships in the runtime image.

**Contract**: Reads `BOOTSTRAP_DATABASE_URL` (provider admin, direct connection), `APP_MIGRATOR_PASSWORD`, and `APP_USER_PASSWORD`.
- Rejects passwords shorter than 32 characters.
- In one transaction: runs `migrations.BootstrapRoles()` and sets both passwords. Neon checks passwords at commit, so they must be set in the same transaction that creates the roles.
- If database `faro` is missing: grants `app_migrator` to the current user, creates the database owned by `app_migrator`, and always revokes the grant. If `faro` exists with another owner, it fails.
- Safe to re-run; a re-run with new passwords rotates them.
- Never prints passwords or DSNs. Discard raw `pgx` DSN parse error details so a malformed `BOOTSTRAP_DATABASE_URL` cannot leak credentials. Quote passwords through Postgres `format('%L')`, since `ALTER ROLE` takes no bind parameters.

#### 3. Managed verification suite

**Files**: `internal/db/managed_test.go` (`package db_test`, build tag `managed`), `internal/dbtest/dbtest.go`, `internal/dbtest/catalog.go`

**Intent**: The same checks run against the CI container and against Neon, and leave no data behind.

**Contract**: Export `IsolationFixtureSQL() string` from `internal/dbtest/dbtest.go` so `managed_test.go` can reuse the embedded fixture, and update the `CatalogViolations` doc comment in `internal/dbtest/catalog.go` (currently says `(as a superuser)`). `managed_test.go` reads `MANAGED_ADMIN_URL` (provider admin on database `faro`), `MANAGED_MIGRATION_URL`, and `MANAGED_DATABASE_URL`; a missing variable fails the test. It asserts that:
- `VerifyRuntimeRole` accepts `app_user` and rejects `app_migrator`;
- `dbtest.CatalogViolations` is empty;
- a venue inserted as venue A is invisible after switching the same transaction to venue B, and the transaction is then rolled back;
- `fixture.sql` (via `dbtest.IsolationFixtureSQL()`) applies as `app_migrator` and its function is owned by `app_definer`, then is rolled back.

Drift tests run only when `MANAGED_SUPERUSER_URL` is set, which only the CI container does, because they alter cluster roles. They check that a superuser run corrects drift and that a managed admin gets the clear error.

#### 4. Make targets, CI, and ignore rules

**Files**: `Makefile`, `scripts/db/test-managed.sh`, `.github/workflows/ci.yml`, `.gitignore`

**Intent**: Run the managed path on every PR and make it one command against Neon.

**Contract**:
- `make test-managed` starts a throwaway `postgres:17` with password auth on a free loopback port and creates an admin with only `CREATEROLE CREATEDB`. It runs `cmd/dbsetup` twice, `faro migrate`, and the suite, and always removes the container.
- `make verify-managed` runs only the suite, against DSNs from the environment.
- `make lint` also vets with `-tags managed`. CI runs `make test-managed`.
- `.gitignore` covers `.env.*` except `.env.example`.

#### 5. Neon project

**Intent**: Create the real database and make the go/no-go decision.

**Contract**: Neon Free, Postgres 17, region `aws-eu-central-1`. Use the **direct** host (no `-pooler`) for all DSNs, with `sslmode=verify-full`. One app instance does not need a pooler, and later `LISTEN/NOTIFY` needs a direct connection. Passwords are randomly generated and kept in a password manager. The admin DSN is stored neither in GitHub nor in Fly.

### Success Criteria:

#### Automated Verification:

- Existing suite passes with the adaptive bootstrap: `make test TEST_FLAGS=-count=1`
- Managed bootstrap passes with a non-superuser admin: `make test-managed`
- Lint passes, including the `managed` tag: `make lint`
- CI is green on the pull request with the managed step included

#### Manual Verification:

- Neon project exists (Postgres 17, Frankfurt), and `cmd/dbsetup` succeeds twice against it
- `faro migrate` succeeds twice against Neon as `app_migrator`
- `make verify-managed` passes against Neon, and the go decision is recorded in `change.md`

**Implementation Note**: After completing this phase and all automated verification passes, pause for manual confirmation before Phase 2. Phase blocks use plain bullets; the checkboxes live in `## Progress`.

---

## Phase 2: Runtime Health, Logging and Shutdown

### Overview

Give the server health endpoints, safe JSON logs, and a shutdown that does not hang on live streams. All of it is testable locally.

### Changes Required:

#### 1. HTTP package and health endpoints

**Files**: `internal/httpapi/router.go`, `internal/httpapi/health.go`

**Intent**: Create the router every later slice extends, with liveness and readiness kept separate.

**Contract**:
- `GET /healthz`: always `200` while the process serves, body `{"status":"ok","version":"<sha>"}`. Never touches the database.
- `GET /readyz`: `200` if a database ping succeeds within 5 s (allows for a Neon wake-up), otherwise `503`. The error is logged and never returned. Both `200` and `503` results are cached for 5 s and concurrent requests share one ping, because the endpoint is public. The shared ping runs on a server-scoped context (5 s timeout, cancelled only on shutdown), while each caller respects its own request context while waiting, so an early client disconnect cannot abort the ping for other callers or poison the cache.
- Both send `Cache-Control: no-store`.
- The router takes its dependencies explicitly: a pinger interface, the version, a logger, and the "stopping" signal for streams.
- `ExtraRoutes` registers additional routes behind the same middleware; Phase 4 mounts the probe through it. (Added after the implementation review, F5.)

#### 2. Request logging and panic recovery

**File**: `internal/httpapi/middleware.go`

**Intent**: One useful line per request that cannot leak a secret by construction.

**Contract**:
- Fields: `request_id`, `method`, `route` (the `ServeMux` pattern, or `unmatched`), `status`, `duration_ms`, `bytes`. Nothing else from the request is logged.
- `request_id` is generated by the server and returned as `X-Request-ID`; an incoming value is ignored.
- Successful `/healthz` and `/readyz` requests are not logged; failures are. `5xx` logs at error level.
- A panic is logged with its stack and `request_id`, and returns `500` if nothing was written yet. `http.ErrAbortHandler` is re-raised.

#### 3. Server wiring

**Files**: `cmd/server/main.go`, `cmd/server/config.go`, `internal/db/db.go`, `internal/db/migrate.go`, `Makefile`

**Intent**: Use the router, emit JSON logs, prevent DSN secret leaks on parse errors, and shut down cleanly with open streams.

**Contract**:
- `slog` default is a JSON handler on stdout with a `version` attribute, for both subcommands. `http.Server.ErrorLog` goes to the same handler.
- `version` is a `main` package variable set with `-ldflags -X` (wired in `Makefile`'s `build` target as well as `Dockerfile`), defaulting to `dev`.
- Validate `DATABASE_URL` and `MIGRATION_DATABASE_URL` in `cmd/server/config.go` and sanitize DSN parse errors in `internal/db` (`Open`, `Migrate`) by discarding raw `pgx` `ParseConfigError` details and returning a safe error naming the variable or operation, so a malformed DSN never leaks its password into logs.
- Pin `cfg.MinConns = 0` and `cfg.MinIdleConns = 0` in `internal/db/db.go` after `pgxpool.ParseConfig` so DSN query parameters cannot silently defeat Neon scale-to-zero.
- `RegisterOnShutdown` triggers the "stopping" signal. The existing 15 s limit stays.

### Success Criteria:

#### Automated Verification:

- `/healthz` returns `200` and never calls the pinger, even when the database is down
- `/readyz` returns `503` without error details when the ping fails, shares one ping across concurrent requests, and does not fail or poison the cache when the first caller disconnects early
- A request with secrets in the header, query string, and path produces a log line containing none of them
- A test stream flushes through the middleware, and shutdown with that stream open finishes within 1 s without an error
- A malformed DSN in config, `db.Open`, or `db.Migrate` returns an error that never contains the password
- Full suite and lint pass: `make test` and `make lint`

#### Manual Verification:

- With `bin/faro` running locally, `make db-down` turns `/readyz` to `503` while `/healthz` stays `200`; `make db-up` restores it without a restart
- Log output is readable JSON, one line per request

**Implementation Note**: After completing this phase and all automated verification passes, pause for manual confirmation before Phase 3.

---

## Phase 3: Container, Fly.io and Auto-Deploy

### Overview

Ship the binary as a container, bring it up on Fly, and let `main` deploy itself.

### Changes Required:

#### 1. Container image

**Files**: `Dockerfile`, `.dockerignore`, `Makefile`, `.github/workflows/ci.yml`

**Intent**: A small, non-root image with the version baked in, built on every PR so a broken Dockerfile never reaches `main`.

**Contract**: Multi-stage build from the Go version in `go.mod`, `CGO_ENABLED=0`, build argument `VERSION`. The runtime image is a static, non-root base with CA certificates, which `sslmode=verify-full` needs. `cmd/dbsetup` is not included. `make image` builds it, and CI runs `make image`.

#### 2. Fly configuration

**File**: `fly.toml`

**Intent**: Commit the settings that `fly launch` gets wrong for a single always-on Machine.

**Contract**:
- `primary_region = "fra"`, one `shared-cpu-1x` Machine with 256 MB.
- `internal_port = 8080`, `force_https = true`, `auto_stop_machines = "off"`, `auto_start_machines = true`, `min_machines_running = 1`.
- An `http_service` check on `GET /healthz`: interval 15 s, timeout 2 s, grace period 20 s.
- `kill_timeout = 20`, longer than the 15 s shutdown limit.
- Deploy strategy `rolling`, and no `release_command`, which would need the migrator secret in the app.
- App names are global on Fly. Use `faro` if free, otherwise pick one at creation and use it everywhere.

#### 3. First deploy

**Intent**: Create the app by hand once, so the pipeline only has to update it.

**Contract**: `fly apps create`, `fly secrets set DATABASE_URL=...` with the `app_user` DSN only, then `fly deploy --ha=false` with `VERSION` set. Exactly one Machine must exist afterwards.

#### 4. Deploy job

**File**: `.github/workflows/ci.yml`

**Intent**: Every push to `main` that passes tests goes live, and a bad release is obvious.

**Contract**:
- Job `deploy` needs `test`, runs only for `main` and never for pull requests, and uses the GitHub environment `production`. `workflow_dispatch` allows a re-run from `main`.
- Steps: `faro migrate`; then `flyctl deploy --remote-only --ha=false` with `VERSION` set to the commit SHA; then the smoke check.
- The smoke check retries for up to 60 s. It requires `/healthz` to return the deployed SHA and `/readyz` to return `200`.
- `MIGRATION_DATABASE_URL` and `FLY_API_TOKEN` are environment secrets, each exposed only to the step that uses it. The app URL is an environment variable.
- Pin `superfly/flyctl-actions` to a commit SHA, because it runs with the deploy token.
- Change the workflow's `cancel-in-progress` to apply only to pull requests, and give `deploy` its own concurrency group that never cancels a running job.

#### 5. GitHub environment

**Intent**: Keep production secrets away from pull requests in a public repository.

**Contract**: Environment `production`, deployment branches limited to `main`, no required reviewer for now. The Fly token is an app-scoped deploy token with an expiry, not a personal token.

### Success Criteria:

#### Automated Verification:

- Image builds: `make image`
- The container runs as non-root against local Postgres, and `/healthz` reports the version it was built with
- `fly config validate` passes
- After the merge, the `main` workflow run is green, including migrate, deploy, and smoke check
- `fly machine list` shows exactly one Machine, in `fra`

#### Manual Verification:

- `fly secrets list` shows `DATABASE_URL` and no migrator or admin credential
- The `production` environment exists, is limited to `main`, and holds both secrets
- Fly logs show JSON lines with no secrets
- Rollback rehearsed: the previous image is redeployed with `fly deploy --image`, `/healthz` reports the old SHA, then `main` is redeployed
- After 30 minutes with no traffic, Neon shows the compute suspended while Fly still reports the Machine healthy

**Implementation Note**: This phase ends with a merge to `main`. After it, pause for manual confirmation before Phase 4.

---

## Phase 4: SSE Probe and Tablet Verification

### Overview

Prove live-connection recovery on real devices through Fly's proxy, then record the results and the operating procedures.

**Recovery targets**, all without touching the page:

| Case | Target |
| --- | --- |
| Quiet period (pings only) | Stream stays open for 10 minutes |
| Sleep/wake | Events resume within 10 s of the screen waking |
| Deploy | Events resume within 10 s of `/healthz` answering again |
| Forced `502` | Events resume within 10 s of the `502` period ending |
| Silent stall (open, no events) | Stream replaced within 60 s |

### Changes Required:

#### 1. Probe server

**Files**: `internal/sseprobe/`, `cmd/server/config.go`, `internal/httpapi/router.go`

**Intent**: A temporary diagnostic that is off by default and can force the failures a tablet will meet.

**Contract**:
- Registered only when `SSE_PROBE_TOKEN` is set; `serve` refuses to start if the token is shorter than 32 characters.
- Routes live under `/_probe/{token}/`. The token is part of the path so logs show only the route pattern. It is compared in constant time, and a mismatch returns `404`.
- `GET stream` sends a `state` event on connect (server time, version, process start time), then a named `ping` every 15 s. Each write has a 10 s deadline. The stream ends on the "stopping" signal. At most 10 concurrent streams; more return `503`.
- `POST fail?seconds=N` (max 60) closes open streams, answers `502` to stream requests for that time, and returns JSON with the applied duration/end timestamp so the probe page can measure recovery from when the `502` period ends.
- `POST stall?seconds=N` (max 120) keeps streams open but suppresses all events; a stream opened during the stall works normally, so recovery is possible.
- Responses set `Cache-Control: no-store` and `Referrer-Policy: no-referrer`.
- Every file carries a comment saying S-03 removes the package.

#### 2. Probe page

**File**: `internal/sseprobe/page.html` (embedded)

**Intent**: Implement the reconnect rules from `architecture.md` §7 in plain JavaScript, and measure them on the device.

**Contract**:
- On any `EventSource` error (including when `readyState` remains `CONNECTING`), closes it immediately and schedules a fresh `EventSource` with backoff starting at 0.5 s and capped at 4 s including jitter.
- Gives up on a connection attempt after 5 s and starts a new one.
- The watchdog replaces the stream after 45 s without any event.
- Reconnects immediately on `visibilitychange` (visible) and `online`.
- While disconnected, polls `/healthz` every second to timestamp when the server is back for the deploy case.
- Shows connection state, a timestamped event log, and the measured recovery time anchored to the right event per case (deploy: `/healthz` returning `200`; forced `502`: end of the `fail` window; sleep/wake: `visibilitychange` to visible; silent stall: stall start). Has buttons for `502` and stall, and one to copy the log.

#### 3. Tablet run

**File**: `context/changes/deploy-health-baseline/tablet-verification.md`

**Intent**: Keep evidence that S-03 can rely on.

**Contract**: One table per device with OS and browser version, each case from the target table, the measured time, and pass/fail. Any failure is fixed and re-run, or recorded as an explicit input for S-03. Afterwards, unset `SSE_PROBE_TOKEN` in Fly.

#### 4. Runbook and docs

**Files**: `docs/runbook.md`, `CLAUDE.md`, `AGENTS.md`, `.env.example`, `context/foundation/architecture.md`, `context/foundation/infrastructure.md`, `context/foundation/roadmap.md`

**Intent**: Someone can operate and recover the service from the repo alone, and the foundation docs match reality.

**Contract**:
- `docs/runbook.md`: first-time setup, deploy, rollback, password rotation, logs, turning the probe on and off, and what to do when each workflow step fails.
- `CLAUDE.md` and `AGENTS.md`: new commands, health endpoints, the logging rule (never log headers, query strings, raw paths, or client IPs), and the expand/contract rule for migrations.
- `architecture.md`: §2 layout additions, and §7 gains the 5 s connect timeout and the measured recovery results.
- `infrastructure.md`: close the verified risks, replace the "Getting Started" steps with a link to the runbook, and explain why the Fly check must not touch the database.
- `roadmap.md`: S-03 removes `internal/sseprobe`; a project-owned domain is required before firmware or the first pilot.

### Success Criteria:

#### Automated Verification:

- Without `SSE_PROBE_TOKEN`, every probe route returns `404`; with a wrong token too
- A short token makes `serve` fail at start-up
- The stream sends `state` first and then pings, and ends within 1 s of shutdown
- `fail` returns `502` and then recovers; `stall` suppresses events only on streams that were already open
- The probe token never appears in captured logs
- Full suite, lint, and image build pass: `make test`, `make lint`, `make image`

#### Manual Verification:

- Events arrive on the live site without buffering delay, and a forced `502` reaches the browser as a `502` through Fly's proxy
- All five cases meet their targets on iPadOS Safari
- All five cases meet their targets on Android Chrome
- `SSE_PROBE_TOKEN` is unset afterwards, and the probe URL returns `404` on the live site
- The runbook's rollback section matches what was done in the Phase 3 rehearsal

**Implementation Note**: This phase needs its own merge to `main` before the tablet run. The deploy case needs a real `fly deploy`, not only a secret change.

---

## Testing Strategy

### Unit Tests:

- Health handlers with a fake pinger: healthy, failing, slow, concurrent, early caller disconnect
- Middleware: field allowlist, unmatched routes, panic before and after the first write, flush through the wrapper
- Probe: token gate, stream limit, `fail` and `stall` timing with injected intervals
- Config: missing DSN, malformed DSN whose password must not appear in the error, short probe token

### Integration Tests:

- Existing cross-venue and catalog suite, unchanged, with the adaptive `roles.sql`
- `make test-managed`: the full managed path with a non-superuser admin and password auth
- `/readyz` against a real test database
- `serve` shutdown with an open stream

### Manual Testing Steps:

1. Run `cmd/dbsetup`, `faro migrate`, and `make verify-managed` against Neon.
2. Merge Phase 3 and watch the first automated deploy.
3. Rehearse the rollback.
4. Run the five recovery cases on each tablet.
5. Unset the probe token and confirm `404`.

## Performance Considerations

- With no traffic, nothing may query the database, or the free quota runs out mid-month. `MinConns` stays at 0, and Fly's check never reaches the database.
- The first database request after an idle period includes Neon's wake-up time. This is acceptable while lamps are simulated; the pilot needs a paid plan with scale-to-zero off.
- Each deploy causes a short outage on the single Machine.

## Migration Notes

- Order for a new environment: `cmd/dbsetup`, then `faro migrate`, then the app.
- F-02 adds no schema migration, so rolling back to any F-02 image is safe.
- If start-up fails repeatedly because Neon is unreachable, Fly may stop restarting the Machine. The runbook covers starting it manually.
- Rotating the `app_user` password breaks new connections until `DATABASE_URL` is updated in Fly, so do both together.

## References

- Roadmap item: `context/foundation/roadmap.md` (F-02)
- Platform research and risks: `context/foundation/infrastructure.md`
- Reconnect rules: `context/foundation/architecture.md` §7
- Previous change: `context/archive/2026-12-16-tenant-isolation-baseline/plan.md` (Migration Notes)
- Neon roles: https://neon.com/docs/manage/roles
- Fly configuration: https://docs.fly.io/reference/configuration
- Fly rollback: https://docs.fly.io/blueprints/rollback-guide

## Progress

> Convention: `- [ ]` pending, `- [x]` done. Append ` — <commit sha>` when a step lands. Do not rename step titles. See `references/progress-format.md`.

### Phase 1: Role Bootstrap and Neon Go/No-Go

#### Automated

- [x] 1.1 Existing suite passes with the adaptive bootstrap — 7697e81
- [x] 1.2 Managed bootstrap passes with a non-superuser admin — 7697e81
- [x] 1.3 Lint passes, including the `managed` tag — 7697e81
- [x] 1.4 CI is green on the pull request with the managed step included — 3253f3f

#### Manual

- [x] 1.5 Neon project exists and `cmd/dbsetup` succeeds twice against it — 7697e81
- [x] 1.6 `faro migrate` succeeds twice against Neon as `app_migrator` — 7697e81
- [x] 1.7 `make verify-managed` passes against Neon and the go decision is recorded — 7697e81

### Phase 2: Runtime Health, Logging and Shutdown

#### Automated

- [x] 2.1 `/healthz` returns `200` and never calls the pinger — df6caae
- [x] 2.2 `/readyz` returns `503` without error details on failure and shares one ping — df6caae
- [x] 2.3 Log line contains no secrets from header, query string, or path — df6caae
- [x] 2.4 Stream flushes through the middleware and shutdown finishes within 1 s — df6caae
- [x] 2.5 Full suite and lint pass — df6caae
- [x] 2.8 Malformed DSN errors never expose the password — df6caae

#### Manual

- [x] 2.6 Stopping and starting local Postgres changes only `/readyz`, without a restart — df6caae
- [x] 2.7 Log output is readable JSON, one line per request — df6caae

### Phase 3: Container, Fly.io and Auto-Deploy

#### Automated

- [x] 3.1 Image builds — 1b08908
- [x] 3.2 Container runs as non-root and `/healthz` reports its version — 1b08908
- [x] 3.3 `fly config validate` passes — 1b08908
- [x] 3.4 `main` workflow run is green, including migrate, deploy, and smoke check — 4b0fa47
- [x] 3.5 Exactly one Machine exists, in `fra` — 1b08908

#### Manual

- [x] 3.6 Fly secrets contain `DATABASE_URL` and no migrator or admin credential — 1b08908
- [x] 3.7 `production` environment is limited to `main` and holds both secrets — 1b08908
- [x] 3.8 Fly logs show JSON lines with no secrets — 1b08908
- [x] 3.9 Rollback rehearsed with the previous image, then `main` redeployed — 4b0fa47
- [x] 3.10 Neon suspends after 30 idle minutes while Fly reports the Machine healthy — 4b0fa47

### Phase 4: SSE Probe and Tablet Verification

#### Automated

- [x] 4.1 Probe routes return `404` without a token configured or with a wrong token — 8f703ef
- [x] 4.2 A short token makes `serve` fail at start-up — 8f703ef
- [x] 4.3 Stream sends `state` then pings, and ends within 1 s of shutdown — 8f703ef
- [x] 4.4 `fail` returns `502` then recovers; `stall` affects only already open streams — 8f703ef
- [x] 4.5 Probe token never appears in captured logs — 8f703ef
- [x] 4.6 Full suite, lint, and image build pass — 8f703ef

#### Manual

- [x] 4.7 Live events arrive without buffering and a forced `502` passes through Fly's proxy — fc6fbc2
- [x] 4.8 All five cases meet their targets on iPadOS Safari — fc6fbc2
- [ ] 4.9 All five cases meet their targets on Android Chrome
- [x] 4.10 Probe token is unset and the live probe URL returns `404` — fc6fbc2
- [x] 4.11 Runbook rollback section matches the Phase 3 rehearsal — fc6fbc2
