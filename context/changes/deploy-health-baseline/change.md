---
change_id: deploy-health-baseline
title: Deployment and runtime health baseline
status: impl_reviewed
created: 2026-12-22
updated: 2026-12-24
archived_at: null
---

## Notes

Roadmap F-02. Three-role model verified on managed Postgres (Neon), health endpoints, structured logging, Fly.io deploy through GitHub Actions, and a live SSE connection verified on real tablets.

### Phase 1 Go/No-Go Decision (2026-12-23)

**GO — Neon Postgres 17 (`aws-eu-central-1`, direct connection, `sslmode=verify-full`).**
- `cmd/dbsetup` succeeded twice against Neon (three-role bootstrap + passwords in one transaction, database `faro` created owned by `app_migrator`).
- `faro migrate` succeeded twice as `app_migrator`.
- `make verify-managed` passed cleanly against Neon (`VerifyRuntimeRole`, `CatalogViolations`, RLS isolation rollback, and `fixture.sql` `SECURITY DEFINER` ownership by `app_definer`).
