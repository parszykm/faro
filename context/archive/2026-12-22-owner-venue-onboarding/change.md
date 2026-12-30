---
change_id: owner-venue-onboarding
title: Owner sign-in and isolated venue onboarding
status: archived
created: 2026-12-22
updated: 2026-12-30
archived_at: 2026-12-30T13:42:54Z
---

## Notes

Roadmap S-01. Delivers owner authentication (email + password, operator-provisioned accounts via CLI, revocable sliding-TTL sessions), single isolated venue creation (`1 venue per owner` in MVP), HTTP API + security middleware integrated with F-02, and the initial embedded React/TypeScript/Tailwind SPA (`web/`) with Warm Lighthouse themes and a lightweight EN/PL dictionary.

Coordination gate (satisfied 2026-12-29): `F-02` (`deploy-health-baseline`, including Neon GO verification) is merged on `main` (`9d7b59e`), this branch is rebased onto `origin/main`, and the plan is aligned with F-02's landed router, managed tests, Dockerfile, fly.toml, and CI. Ready for `/10x-implement owner-venue-onboarding phase 1`.
