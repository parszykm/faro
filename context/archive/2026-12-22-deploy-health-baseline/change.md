---
change_id: deploy-health-baseline
title: Deployment and runtime health baseline
status: archived
created: 2026-12-22
updated: 2026-12-30
archived_at: 2026-12-30T13:44:11Z
---

## Notes

Roadmap F-02. Three-role model verified on managed Postgres (Neon), health endpoints, structured logging, Fly.io deploy through GitHub Actions, and a live SSE connection verified on real tablets.

### Phase 1 Go/No-Go Decision (2026-12-23)

**GO — Neon Postgres 17 (`aws-eu-central-1`, direct connection, `sslmode=verify-full`).**
- `cmd/dbsetup` succeeded twice against Neon (three-role bootstrap + passwords in one transaction, database `faro` created owned by `app_migrator`).
- `faro migrate` succeeded twice as `app_migrator`.
- `make verify-managed` passed cleanly against Neon (`VerifyRuntimeRole`, `CatalogViolations`, RLS isolation rollback, and `fixture.sql` `SECURITY DEFINER` ownership by `app_definer`).

### Rollback Rehearsal (2026-12-24)

Input for `docs/runbook.md` (Phase 4).

- Find the image with `fly releases --app parszykm-faro --image`, then roll back with `fly deploy --app parszykm-faro --ha=false --image <image>`. Took 18 s; `/healthz` reported `df6caae` and `/readyz` returned `200`.
- Returned to `main` with `gh workflow run ci.yml --ref main` (run 51603785926, about 2.5 minutes including tests); `/healthz` reported `4b0fa47` again.
- Polling `/healthz` about once a second saw no failed request in either direction. The slowest answered in 2.8 s, during the Machine swap back to `main`.

### Neon Idle and Wake-Up Check (2026-12-24)

- The Neon console showed the primary compute `Idle` about 29 minutes after the last known query. From 15:30 to 16:00 the Fly Machine stayed `started` with its check passing, without a restart, and every `/healthz` sample returned `200`.
- First `/readyz` after about 35 idle minutes: `200` in **4.74 s**, measured from a laptop. Warm calls took 0.15–0.17 s, so the wake-up cost about 4.6 s. This is a single sample.
- That is close to the 5 s `/readyz` ping timeout, so a slower wake-up would return one `503`. Fly does not use `/readyz`, and the deploy smoke check runs after migration and start-up have already woken the database.

### Tablet Verification (2026-12-29)

- Tested live on `https://parszykm-faro.fly.dev` (`9d7b59e`) using **iPhone 12 (iOS 26.5.2, Safari 26.5.2)** as WebKit proxy for iPadOS Safari; all five cases passed (`tablet-verification.md`, `architecture.md` §7): quiet `600.06 s` (max gap `15.11 s`), sleep/wake `0.27 s`, deploy `0.00 s` after `/healthz` (`1.32 s` offline), forced `502` `2.03 s`, silent stall `44.79 s`.
- **Android Chrome (`4.9`)** was not run (no Android device available) and is recorded in `tablet-verification.md`, `architecture.md` §7, and `roadmap.md` (`S-03`) as an explicit carry-forward for S-03 (alongside physical iPad hardware verification).
- `SSE_PROBE_TOKEN` unset in Fly (`fly secrets list` shows only `DATABASE_URL`) and probe URL confirmed returning `404`.
