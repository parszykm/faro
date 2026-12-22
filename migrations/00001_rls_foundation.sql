-- Shared building blocks for tenant isolation. Every later tenant migration
-- relies on these objects:
--
--   app_sys                 Schema owned by app_definer. The only place
--                           SECURITY DEFINER functions may live, so the
--                           cross-venue bypass surface is one reviewable list.
--   app_current_venue_id()  The single fail-closed expression all tenant
--                           policies call. Missing or empty setting -> NULL
--                           (matches nothing); malformed setting -> cast error.
--   default privileges      New functions get no EXECUTE for PUBLIC; each
--                           function must grant EXECUTE explicitly.

-- +goose Up
CREATE SCHEMA app_sys AUTHORIZATION app_definer;
GRANT USAGE ON SCHEMA app_sys TO app_user;

-- +goose StatementBegin
CREATE FUNCTION public.app_current_venue_id()
    RETURNS uuid
    LANGUAGE sql
    STABLE
    SECURITY INVOKER
    SET search_path = pg_catalog
AS $$
    SELECT NULLIF(current_setting('app.current_venue_id', true), '')::uuid
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION public.app_current_venue_id() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.app_current_venue_id() TO app_user;

ALTER DEFAULT PRIVILEGES FOR ROLE app_migrator REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE app_definer REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;

-- +goose Down
ALTER DEFAULT PRIVILEGES FOR ROLE app_definer GRANT EXECUTE ON FUNCTIONS TO PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE app_migrator GRANT EXECUTE ON FUNCTIONS TO PUBLIC;

DROP FUNCTION public.app_current_venue_id();
DROP SCHEMA app_sys;
