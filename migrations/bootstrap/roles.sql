-- Faro cluster-level role bootstrap.
--
-- Creates (or re-asserts) the three roles of the tenant-isolation model:
--
--   app_migrator  LOGIN    Runs goose migrations and owns schema objects.
--                          Member of app_definer so it can hand function
--                          ownership to it (ALTER FUNCTION ... OWNER TO).
--   app_user      LOGIN    Runtime role. Subject to forced RLS. Never a
--                          member of app_definer or app_migrator.
--   app_definer   NOLOGIN  Owns schema app_sys and the approved SECURITY
--                          DEFINER functions (the reviewable bypass surface).
--
-- None of the roles is SUPERUSER, BYPASSRLS or CREATEROLE.
--
-- Properties:
--   * Idempotent: safe to run any number of times; attributes are re-asserted
--     on every run so drift is corrected.
--   * Sets no passwords. Local Docker and CI use loopback trust auth;
--     production credentials are provisioned separately (F-02).
--   * Creates no databases.
--   * Requires a superuser (local Docker / CI). Managed providers may need a
--     provider-specific variant (see plan Migration Notes).
--
-- Consumers: docker-compose initdb (local), internal/dbtest harness
-- (local + CI), production bootstrap (F-02).

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'app_migrator') THEN
        CREATE ROLE app_migrator LOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'app_user') THEN
        CREATE ROLE app_user LOGIN;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'app_definer') THEN
        CREATE ROLE app_definer NOLOGIN;
    END IF;
END
$$;

ALTER ROLE app_migrator LOGIN   NOSUPERUSER NOBYPASSRLS NOCREATEROLE NOCREATEDB NOREPLICATION;
ALTER ROLE app_user     LOGIN   NOSUPERUSER NOBYPASSRLS NOCREATEROLE NOCREATEDB NOREPLICATION;
ALTER ROLE app_definer  NOLOGIN NOSUPERUSER NOBYPASSRLS NOCREATEROLE NOCREATEDB NOREPLICATION;

-- Membership: app_migrator -> app_definer (needed to transfer function
-- ownership). app_user must never hold either privileged role; remove any
-- drifted membership instead of only warning about it.
DO $$
DECLARE
    privileged text;
BEGIN
    IF NOT pg_has_role('app_migrator', 'app_definer', 'MEMBER') THEN
        GRANT app_definer TO app_migrator;
    END IF;

    FOREACH privileged IN ARRAY ARRAY['app_definer', 'app_migrator'] LOOP
        IF EXISTS (
            SELECT 1
            FROM pg_auth_members m
            JOIN pg_roles r ON r.oid = m.roleid
            JOIN pg_roles u ON u.oid = m.member
            WHERE u.rolname = 'app_user'
              AND r.rolname = privileged
        ) THEN
            EXECUTE format('REVOKE %I FROM app_user', privileged);
        END IF;
    END LOOP;
END
$$;
