-- Test-only isolation fixture. Applied by dbtest.WithIsolationFixture() as
-- app_migrator on top of the production migrations. Never part of
-- migrations/.
--
-- isolation_probe              a venue-scoped child table following the
--                              convention in 00002_venues.sql
-- app_sys.probe_venue_by_label the template for real system-path lookups
--                              (device secret, pairing code): SECURITY
--                              DEFINER in app_sys, owned by app_definer,
--                              pinned search_path, EXECUTE for app_user only,
--                              returns a minimal identifier

CREATE TABLE public.isolation_probe (
    id       uuid PRIMARY KEY,
    venue_id uuid NOT NULL REFERENCES public.venues (id),
    label    text NOT NULL UNIQUE
);
CREATE INDEX isolation_probe_venue_id_idx ON public.isolation_probe (venue_id, id);

ALTER TABLE public.isolation_probe ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.isolation_probe FORCE ROW LEVEL SECURITY;

CREATE POLICY isolation_probe_tenant ON public.isolation_probe
    FOR ALL
    TO app_user
    USING (venue_id = public.app_current_venue_id())
    WITH CHECK (venue_id = public.app_current_venue_id());

CREATE POLICY isolation_probe_definer_read ON public.isolation_probe
    FOR SELECT
    TO app_definer
    USING (true);

-- DELETE (unlike venues) so delete isolation is testable.
GRANT SELECT, INSERT, UPDATE, DELETE ON public.isolation_probe TO app_user;
GRANT SELECT ON public.isolation_probe TO app_definer;

CREATE FUNCTION app_sys.probe_venue_by_label(p_label text)
    RETURNS uuid
    LANGUAGE sql
    STABLE
    SECURITY DEFINER
    SET search_path = pg_catalog, public
AS $$
    SELECT venue_id FROM public.isolation_probe WHERE label = p_label
$$;

ALTER FUNCTION app_sys.probe_venue_by_label(text) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.probe_venue_by_label(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.probe_venue_by_label(text) TO app_user;
