# Deployment and Runtime Health Baseline (F-02) — Plan Brief

> Full plan: `context/changes/deploy-health-baseline/plan.md`

## What & Why

Put Faro live on Fly.io with a Neon database, health endpoints, safe logs, and automated deploys, then prove on real tablets that a live connection recovers by itself. This comes before any user-facing feature because the managed database might reject the F-01 role model, and because deployment is the least familiar part of the project.

## Starting Point

F-01 delivered the isolation boundary, a binary with `serve` and `migrate`, and CI. The server has no routes, logs are plain text, and nothing is deployed. `roles.sql` works only for a superuser, which managed Postgres does not give us.

## Desired End State

A push to `main` runs tests, migrates the database, deploys, and confirms that the new version is serving. The live app holds only the restricted `app_user` credential. An iPad and an Android device both recover from sleep, a deploy, a `502`, and a silent stall without anyone touching them.

## Key Decisions Made

| Decision | Choice | Why |
| --- | --- | --- |
| Health check | `/healthz` checks the process only; `/readyz` checks the database | A database blip must not take the site down, and polling the database would exhaust Neon's free quota |
| Role setup | One `roles.sql` that adapts, plus a small Go setup command | One source of truth for the security model, tested in CI before it reaches Neon |
| Deploy trigger | Automatic on `main` after tests | Matches `tech-stack.md`; an approval step can be added before the pilot |
| Migrations | Separate CI step, with a secret held only in GitHub | A compromised server must not hold credentials that bypass isolation |
| Failed deploy | Fail loudly, roll back by hand | Simple and predictable; rehearsed once in Phase 3 |
| Hostname | `*.fly.dev` now | No purchase or DNS work blocks the deploy; an own domain is needed before firmware |
| Tablet test | Token-gated probe page, removed in S-03 | Repeatable, off by default, and shows the reconnect logic S-03 needs |
| Devices | One iPad and one Android | Covers both browsers the PRD requires |
| Recovery target | 10 s after the server is back or the screen wakes; 60 s for a silent stall | Measurable, and separates our logic from Fly's restart time |
| Logging | JSON with a fixed list of safe fields | Secrets cannot leak through logs |

## Scope

**In scope:** adaptive role bootstrap and Neon verification, health endpoints, request logging, shutdown with open streams, Dockerfile, `fly.toml`, deploy job, rollback rehearsal, SSE probe, tablet evidence, runbook.

**Out of scope:** custom domain, auth, bar screen, event broker, React app, staging, alerting, automatic rollback, second Machine, paid database plan.

## Architecture / Approach

GitHub Actions runs tests, then `faro migrate` against Neon as `app_migrator`, then deploys one always-on Fly Machine in Frankfurt, which connects to Neon as `app_user`. A smoke check confirms the new commit is serving and can reach the database. HTTP code lives in `internal/httpapi`; the probe is a separate package that S-03 deletes.

## Phases at a Glance

| Phase | What it delivers | Key risk |
| --- | --- | --- |
| 1. Role bootstrap and Neon go/no-go | Role model proven on Neon and in CI | Neon rejects part of it; work stops and the provider is re-planned |
| 2. Health, logging, shutdown | Production-ready runtime, tested locally | Logging middleware breaks streaming |
| 3. Container, Fly, auto-deploy | Live app deployed from `main` | Unfamiliar platform; secrets in the wrong place |
| 4. SSE probe and tablet test | Recovery proven on two devices, plus a runbook | Safari or Fly's proxy behaves differently from the docs |

**Prerequisites:** a Neon account, a Fly.io account with a payment card, `flyctl`, admin rights on the GitHub repo, an iPad, and an Android device.

**Effort:** four phases and two merges to `main`. The code is small; the steps that need you are account setup, the rollback rehearsal, and the tablet session.

## Open Risks & Assumptions

- The role model passed on a simulated managed admin (Postgres 17), but not yet on Neon itself.
- Fly shows "healthy" during a database outage. Without alerting, you would notice only through `/readyz` or the logs.
- `/readyz` is public, so outside traffic could keep the free database awake. Caching limits the load but not this effect.
- Every push to `main`, including docs, causes a short outage. This is fine only while lamps are simulated.

## Success Criteria (Summary)

- `make verify-managed` passes against Neon with the role model unchanged.
- A push to `main` goes live without manual steps, and a rollback has been done once.
- Both tablets meet all five recovery targets, with the measurements recorded.
