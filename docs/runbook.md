# Faro Runbook

How to set up, deploy, and recover the production service.

| What | Where |
| --- | --- |
| App | Fly.io `parszykm-faro`, one Machine in `fra`, https://parszykm-faro.fly.dev |
| Database | Neon, Postgres 17, `aws-eu-central-1`, database `faro` |
| Pipeline | `.github/workflows/ci.yml`: test, migrate, deploy, smoke check on every push to `main` |

| Credential | Stored in |
| --- | --- |
| Provider admin DSN | Password manager only. Never in GitHub or Fly |
| `app_migrator` DSN | GitHub environment `production` secret `MIGRATION_DATABASE_URL`, and password manager for operator CLI (`faro owner`, `faro lamp`); never in Fly |
| `app_user` DSN | Fly secret `DATABASE_URL` |
| Fly deploy token | GitHub environment `production`, secret `FLY_API_TOKEN` |

All Neon DSNs use the **direct** host (no `-pooler`) and `sslmode=verify-full`.

To keep a secret out of shell history, read it with `read -rs NAME` and then `export NAME`.

## Check the service

```bash
curl -i https://parszykm-faro.fly.dev/healthz   # process is up; shows the running commit SHA
curl -i https://parszykm-faro.fly.dev/readyz    # process can also reach the database
fly status --app parszykm-faro
```

| `/healthz` | `/readyz` | Meaning |
| --- | --- | --- |
| 200 | 200 | Healthy |
| 200 | 503 | The app runs but the database did not answer within 5 s |
| no answer | no answer | The app is down |

After 5 idle minutes Neon suspends the database. The first `/readyz` then takes about 5 s (4.7 s measured) and can return one `503`. Try again before investigating.

Do not point a Fly health check or a frequent monitor at `/readyz`: it would keep the free database awake and use up its monthly hours, and a database outage would take the whole app out of routing.

## Logs

```bash
fly logs --app parszykm-faro             # live
fly logs --app parszykm-faro --no-tail   # recent lines
```

Logs are JSON. Each response carries `X-Request-ID`, which matches `request_id` in the logs. Successful health checks are not logged. Logs never contain headers, query strings, raw paths, or client IPs.

## Deploy

Merge to `main`. The workflow migrates Neon, deploys, and checks that `/healthz` reports the new commit and `/readyz` returns `200`. Each deploy causes a short outage, because there is one Machine.

Deploy `main` again without a new commit:

```bash
gh workflow run ci.yml --ref main
```

The migration runs before the new binary is live, and a rollback does not undo it. Every migration must therefore work with the previous binary: add first, and remove only in a later release (expand/contract).

## Roll back

1. Find the image of the last good release:

   ```bash
   fly releases --app parszykm-faro --image
   ```

2. Deploy it (18 s in the rehearsal on 2026-12-24):

   ```bash
   fly deploy --app parszykm-faro --ha=false --image registry.fly.io/parszykm-faro:<deployment-tag>
   ```

3. Check that `/healthz` reports the old commit and `/readyz` returns `200`.
4. Revert or fix the bad commit on `main`. **Any push to `main` or manual workflow run replaces the rolled-back version**, so do not merge anything else first.

The database schema is not rolled back.

## When a workflow step fails

| Step | Production now | What to do |
| --- | --- | --- |
| `test` job | Unchanged | Fix the code |
| Migrate database | Old version. Migrations before the failing one are applied | Read the step log. Fix the migration and push. If Neon was unreachable or out of hours, check its console and re-run |
| Deploy to Fly.io | Migrated database, and usually the old version. The Machine may be stopped | `fly status` and `fly logs`. Re-run the job, or roll back if the app is down |
| Smoke check | New version is probably live but unhealthy | Check both endpoints. If `/healthz` is wrong, read the logs and roll back. If only `/readyz` fails, check Neon and `DATABASE_URL` |

If start-up fails repeatedly, for example because Neon is unreachable, Fly may stop restarting the Machine. Once the cause is fixed:

```bash
fly machine list --app parszykm-faro
fly machine start <machine-id> --app parszykm-faro
```

## Rotate passwords

`cmd/dbsetup` sets **both** passwords, so provide the current value for a role you do not want to change. New connections with an old password fail until its DSN is updated, so have the new DSNs ready.

1. Generate URL-safe passwords with `openssl rand -hex 24` and save them in the password manager.
2. Export `BOOTSTRAP_DATABASE_URL`, `APP_MIGRATOR_PASSWORD`, and `APP_USER_PASSWORD`, then run `go run ./cmd/dbsetup`.
3. Update the app. This restarts the Machine:

   ```bash
   printf %s "$DATABASE_URL" | fly secrets set --app parszykm-faro DATABASE_URL=-
   ```

4. Update the pipeline. `gh` asks for the value:

   ```bash
   gh secret set MIGRATION_DATABASE_URL --env production
   ```

5. Check `/readyz`, then run the workflow once to prove the migrator DSN.

The Fly deploy token expires on 2027-03-24. Replace it before then: create one with `fly tokens create deploy --app parszykm-faro --expiry 2160h`, then run `gh secret set FLY_API_TOKEN --env production` and paste the whole string, including `FlyV1 `.

## Set up a new environment

1. Create a Neon project: Postgres 17, `aws-eu-central-1`.
2. Create roles and the database with `go run ./cmd/dbsetup` (variables as in "Rotate passwords"). It is safe to re-run.
3. Run `go run ./cmd/server migrate` with `MIGRATION_DATABASE_URL` set to the `app_migrator` DSN.
4. Run `make verify-managed` with `MANAGED_ADMIN_URL` (admin, database `faro`), `MANAGED_MIGRATION_URL`, and `MANAGED_DATABASE_URL`. Stop if it fails: tenant isolation is not proven.
5. Create the app with `fly apps create <name>` and set the name in `fly.toml`. Set `DATABASE_URL` as in "Rotate passwords", using the `app_user` DSN only.
6. Deploy once by hand and check that exactly one Machine exists:

   ```bash
   fly deploy --ha=false --build-arg VERSION="$(git rev-parse HEAD)"
   fly machine list
   ```

7. In GitHub, create the environment `production`, limited to `main`, with the secrets `MIGRATION_DATABASE_URL` and `FLY_API_TOKEN` and the variable `APP_URL`.

## Manage owner accounts (operator CLI)

Owner accounts are created manually by the operator (no public sign-up in MVP). Run from a trusted machine with `MIGRATION_DATABASE_URL` set to the `app_migrator` direct Neon DSN (`sslmode=verify-full`):

```bash
go run ./cmd/server owner create --email owner@restaurant.com --generate
go run ./cmd/server owner reset-password --email owner@restaurant.com --generate
```

Omit `--generate` to enter a password interactively without echo. Resetting a password immediately revokes all active sessions for that owner.

## Register lamps (operator CLI)

Unpaired lamps are registered by the operator from a trusted machine with `MIGRATION_DATABASE_URL` set to the `app_migrator` direct Neon DSN (`sslmode=verify-full`):

```bash
go run ./cmd/server lamp create --count 3 --base-url https://parszykm-faro.fly.dev
```

- `--count` defaults to `1` and accepts `1–100`; the entire batch commits or rolls back atomically.
- `--base-url` falls back to `PUBLIC_ORIGIN`; if neither is set, codes and secrets are printed without pairing links.
- Each lamp's `device_secret` is printed once after commit and only its SHA-256 hash is stored in PostgreSQL. **Lost device secrets cannot be recovered** — register a new lamp instead.

## Urgent threshold

`ESCALATION_THRESHOLD_SECONDS` sets how long a call waits before the bar screen marks it `Urgent`. The default is `300` (5 minutes); keep it in production by leaving the variable unset. For a local test, start `bin/faro serve` with a low value such as `10`.

## Test with simulated lamps

The simulator runs only on your computer and calls Faro exactly as a real lamp does.

```bash
make sim                                                # local Faro on port 8080
make sim FARO_TARGET=https://parszykm-faro.fly.dev      # production
```

Open http://127.0.0.1:5179 and paste the whole output of `faro lamp create`. On production, pair these lamps only to a dedicated test venue.

The page keeps device secrets in that browser's local storage until you remove the lamps. Use **Clear all** when you finish.

| Response | Meaning |
| --- | --- |
| `202` | Accepted. Also returned when the lamp is already waiting |
| `401` | No lamp has this secret |
| `403` | The lamp is not paired to a venue |
| `429` | Too many presses. Wait for the time shown |

### Clear test calls

A waiting lamp cannot create a second call, and staff cannot dismiss calls until S-04. To repeat a test, delete the calls of the **test venue only**. Connect with `psql` as `app_migrator`.

First find the venue. `app_migrator` can read every venue, so check the name and owner carefully:

```sql
SELECT v.id, v.name, o.email FROM public.venues v JOIN public.owners o ON o.id = v.owner_id;
```

Then delete its calls:

```sql
BEGIN;
ALTER TABLE public.active_calls NO FORCE ROW LEVEL SECURITY;
DELETE FROM public.active_calls WHERE venue_id = '<test venue id>';
ALTER TABLE public.active_calls FORCE ROW LEVEL SECURITY;
COMMIT;
```

- Run all five statements in one transaction. Without `NO FORCE`, the `DELETE` reports `0` rows and removes nothing. If a statement fails, run `ROLLBACK`.
- The table is locked until `COMMIT`, so calls from every venue wait. Commit right away.
- Open `/bar` and `/app` pages are not told about the change. Reload them.

Check that protection is back on. Both values must be `t`:

```sql
SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = 'public.active_calls'::regclass;
```
