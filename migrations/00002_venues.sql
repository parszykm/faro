-- Tenant root table.
--
-- Convention for every venue-scoped child table added by later slices:
--   * column  venue_id uuid NOT NULL REFERENCES venues(id), leading every index
--   * ALTER TABLE ... ENABLE ROW LEVEL SECURITY and FORCE ROW LEVEL SECURITY
--   * policy  <table>_tenant FOR ALL TO app_user
--               USING (venue_id = app_current_venue_id())
--               WITH CHECK (venue_id = app_current_venue_id())
--   * policies and grants for app_definer only when an approved app_sys
--     SECURITY DEFINER function needs them, least privilege per operation
--   * never a policy for PUBLIC; never a grant to PUBLIC
--   * views WITH (security_invoker = true); no materialized views for app_user
--   * UNIQUE constraints on user-chosen values lead with venue_id
--
-- Data migrations (backfills) on tenant tables: FORCE RLS also applies to
-- the owner app_migrator, which has no write policy, so a plain UPDATE in a
-- goose migration silently affects 0 rows. In the same migration run
--   ALTER TABLE t NO FORCE ROW LEVEL SECURITY; <backfill>;
--   ALTER TABLE t FORCE ROW LEVEL SECURITY;
-- (the catalog drift test fails the build if FORCE is not restored).
--
-- No DELETE on venues for anyone: venue deletion is out of MVP scope.

-- +goose Up
CREATE TABLE public.venues (
    id         uuid        PRIMARY KEY,
    name       text        NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 120),
    created_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE public.venues ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.venues FORCE ROW LEVEL SECURITY;

CREATE POLICY venues_tenant ON public.venues
    FOR ALL
    TO app_user
    USING (id = public.app_current_venue_id())
    WITH CHECK (id = public.app_current_venue_id());

CREATE POLICY venues_definer_read ON public.venues
    FOR SELECT
    TO app_definer
    USING (true);

GRANT SELECT, INSERT, UPDATE ON public.venues TO app_user;
GRANT SELECT ON public.venues TO app_definer;

-- +goose Down
DROP TABLE public.venues;
