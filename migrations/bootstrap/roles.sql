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
-- None of the roles is SUPERUSER, BYPASSRLS, CREATEROLE, CREATEDB or
-- REPLICATION.
--
-- Properties:
--   * Idempotent: safe to run any number of times.
--   * Adaptive: inspects pg_roles and issues ALTER ROLE only for attributes
--     that differ from the model. When an attribute has drifted and the
--     current role lacks privilege to fix it, raises an exception naming the
--     role and attribute.
--   * Works as either a superuser (local Docker / CI) or a non-superuser
--     admin with CREATEROLE (managed providers such as Neon).
--   * Sets no passwords. Local Docker and CI use loopback trust auth;
--     managed deployments set passwords via cmd/dbsetup in the same
--     transaction.
--   * Creates no databases.
--
-- Consumers: docker-compose initdb (local), internal/dbtest harness
-- (local + CI), cmd/dbsetup (managed / production).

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

-- Re-assert role attributes only where they differ from the model so a
-- non-superuser admin can run this script cleanly when there is no drift,
-- while drift is still corrected where permitted and flagged clearly where not.
DO $$
DECLARE
    spec record;
    cur  record;
    fix  record;
BEGIN
    FOR spec IN
        SELECT * FROM (VALUES
            ('app_migrator', true),
            ('app_user',     true),
            ('app_definer',  false)
        ) AS t(rolname, want_login)
    LOOP
        SELECT rolsuper, rolbypassrls, rolcreaterole, rolcreatedb, rolreplication, rolcanlogin
        INTO STRICT cur
        FROM pg_roles
        WHERE rolname = spec.rolname;

        FOR fix IN
            SELECT * FROM (VALUES
                ('SUPERUSER',   cur.rolsuper,       false,           'NOSUPERUSER'),
                ('BYPASSRLS',   cur.rolbypassrls,   false,           'NOBYPASSRLS'),
                ('CREATEROLE',  cur.rolcreaterole,  false,           'NOCREATEROLE'),
                ('CREATEDB',    cur.rolcreatedb,    false,           'NOCREATEDB'),
                ('REPLICATION', cur.rolreplication, false,           'NOREPLICATION'),
                ('LOGIN',       cur.rolcanlogin,    spec.want_login, CASE WHEN spec.want_login THEN 'LOGIN' ELSE 'NOLOGIN' END)
            ) AS a(attr, actual, desired, clause)
            WHERE a.actual IS DISTINCT FROM a.desired
        LOOP
            BEGIN
                EXECUTE format('ALTER ROLE %I %s', spec.rolname, fix.clause);
            EXCEPTION WHEN insufficient_privilege THEN
                RAISE EXCEPTION 'cannot correct drifted attribute % on role % as %: %',
                    fix.attr, spec.rolname, current_user, SQLERRM
                    USING ERRCODE = 'insufficient_privilege';
            END;
        END LOOP;
    END LOOP;
END
$$;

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

    -- REVOKE only warns when another role made the grant, so verify.
    FOREACH privileged IN ARRAY ARRAY['app_definer', 'app_migrator'] LOOP
        IF pg_has_role('app_user', privileged, 'MEMBER') THEN
            RAISE EXCEPTION 'cannot remove membership of app_user in % as %: revoke it as the role that granted it',
                privileged, current_user
                USING ERRCODE = 'insufficient_privilege';
        END IF;
    END LOOP;
END
$$;
