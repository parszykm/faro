-- Owner accounts, revocable owner sessions, 1:1 venue ownership, and the
-- reviewable app_sys SECURITY DEFINER auth/operator surface (S-01).
--
-- Security model:
--   * public.owners and public.owner_sessions have ENABLE + FORCE RLS with
--     policies and grants ONLY for app_definer (zero grants and zero policies
--     for app_user or PUBLIC). This keeps auth tables unreachable directly
--     from app_user and satisfies CatalogViolations with zero allowlist entries.
--   * Operator-only functions (create_owner, reset_owner_password) grant
--     EXECUTE exclusively to app_migrator, never app_user.
--   * Runtime auth functions grant EXECUTE exclusively to app_user.
--   * public.venues gains owner_id NOT NULL UNIQUE (1 venue per owner in MVP)
--     as DEFERRABLE INITIALLY IMMEDIATE: checked per statement at runtime,
--     while letting rolled-back managed isolation probes defer the FK without
--     committing a synthetic owner.

-- +goose Up
CREATE TABLE public.owners (
    id            uuid        PRIMARY KEY,
    email         text        NOT NULL UNIQUE
                              CHECK (email = lower(btrim(email))
                                 AND length(email) BETWEEN 3 AND 254
                                 AND position('@' IN email) > 1),
    password_hash text        NOT NULL CHECK (length(password_hash) > 0),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE public.owners ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.owners FORCE ROW LEVEL SECURITY;

CREATE POLICY owners_definer_select ON public.owners
    FOR SELECT
    TO app_definer
    USING (true);

CREATE POLICY owners_definer_insert ON public.owners
    FOR INSERT
    TO app_definer
    WITH CHECK (true);

CREATE POLICY owners_definer_update ON public.owners
    FOR UPDATE
    TO app_definer
    USING (true)
    WITH CHECK (true);

GRANT SELECT, INSERT, UPDATE ON public.owners TO app_definer;

CREATE TABLE public.owner_sessions (
    id                  uuid        PRIMARY KEY,
    owner_id            uuid        NOT NULL REFERENCES public.owners (id) ON DELETE CASCADE,
    token_hash          bytea       NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at          timestamptz NOT NULL DEFAULT now(),
    expires_at          timestamptz NOT NULL,
    absolute_expires_at timestamptz NOT NULL CHECK (absolute_expires_at >= expires_at),
    last_seen_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX owner_sessions_owner_id_idx   ON public.owner_sessions (owner_id);
CREATE INDEX owner_sessions_expires_at_idx ON public.owner_sessions (expires_at);

ALTER TABLE public.owner_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.owner_sessions FORCE ROW LEVEL SECURITY;

CREATE POLICY owner_sessions_definer_select ON public.owner_sessions
    FOR SELECT
    TO app_definer
    USING (true);

CREATE POLICY owner_sessions_definer_insert ON public.owner_sessions
    FOR INSERT
    TO app_definer
    WITH CHECK (true);

CREATE POLICY owner_sessions_definer_update ON public.owner_sessions
    FOR UPDATE
    TO app_definer
    USING (true)
    WITH CHECK (true);

CREATE POLICY owner_sessions_definer_delete ON public.owner_sessions
    FOR DELETE
    TO app_definer
    USING (true);

GRANT SELECT, INSERT, UPDATE, DELETE ON public.owner_sessions TO app_definer;

ALTER TABLE public.venues
    ADD COLUMN owner_id uuid NOT NULL
        CONSTRAINT venues_owner_id_fkey REFERENCES public.owners (id) DEFERRABLE INITIALLY IMMEDIATE,
    ADD CONSTRAINT venues_owner_id_key UNIQUE (owner_id);

-- Operator-only functions (EXECUTE granted exclusively to app_migrator).

-- +goose StatementBegin
CREATE FUNCTION app_sys.create_owner(p_id uuid, p_email text, p_password_hash text)
    RETURNS uuid
    LANGUAGE sql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
    INSERT INTO public.owners (id, email, password_hash)
    VALUES (p_id, lower(btrim(p_email)), p_password_hash)
    RETURNING id
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.create_owner(uuid, text, text) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.create_owner(uuid, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.create_owner(uuid, text, text) TO app_migrator;

-- +goose StatementBegin
CREATE FUNCTION app_sys.reset_owner_password(p_email text, p_password_hash text)
    RETURNS boolean
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_owner_id uuid;
BEGIN
    UPDATE public.owners
       SET password_hash = p_password_hash,
           updated_at    = pg_catalog.now()
     WHERE email = lower(btrim(p_email))
    RETURNING id INTO v_owner_id;

    IF v_owner_id IS NULL THEN
        RETURN false;
    END IF;

    DELETE FROM public.owner_sessions
     WHERE owner_id = v_owner_id;

    RETURN true;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.reset_owner_password(text, text) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.reset_owner_password(text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.reset_owner_password(text, text) TO app_migrator;

-- Runtime auth functions (EXECUTE granted exclusively to app_user).

-- +goose StatementBegin
CREATE FUNCTION app_sys.lookup_owner_by_email(p_email text)
    RETURNS TABLE (
        owner_id      uuid,
        email         text,
        password_hash text,
        venue_id      uuid
    )
    LANGUAGE sql
    STABLE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
    SELECT o.id, o.email, o.password_hash, v.id
    FROM public.owners o
    LEFT JOIN public.venues v ON v.owner_id = o.id
    WHERE o.email = lower(btrim(p_email))
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.lookup_owner_by_email(text) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.lookup_owner_by_email(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.lookup_owner_by_email(text) TO app_user;

-- Returns false without creating a session when the password hash the caller
-- verified is no longer current. FOR SHARE serializes this check with
-- reset_owner_password, so a login that is in flight during a reset can never
-- leave a session behind.
-- +goose StatementBegin
CREATE FUNCTION app_sys.create_owner_session(
    p_id                     uuid,
    p_owner_id               uuid,
    p_verified_password_hash text,
    p_token_hash             bytea,
    p_expires_at             timestamptz,
    p_absolute_expires_at    timestamptz
)
    RETURNS boolean
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    PERFORM 1
       FROM public.owners
      WHERE id = p_owner_id
        AND password_hash = p_verified_password_hash
        FOR SHARE;
    IF NOT FOUND THEN
        RETURN false;
    END IF;

    DELETE FROM public.owner_sessions
     WHERE owner_id = p_owner_id
       AND (expires_at <= pg_catalog.now() OR absolute_expires_at <= pg_catalog.now());

    INSERT INTO public.owner_sessions (id, owner_id, token_hash, expires_at, absolute_expires_at)
    VALUES (p_id, p_owner_id, p_token_hash, p_expires_at, p_absolute_expires_at);

    RETURN true;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.create_owner_session(uuid, uuid, text, bytea, timestamptz, timestamptz) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.create_owner_session(uuid, uuid, text, bytea, timestamptz, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.create_owner_session(uuid, uuid, text, bytea, timestamptz, timestamptz) TO app_user;

-- +goose StatementBegin
CREATE FUNCTION app_sys.authenticate_owner_session(p_token_hash bytea)
    RETURNS TABLE (
        session_id uuid,
        owner_id   uuid,
        email      text,
        venue_id   uuid,
        expires_at timestamptz,
        refreshed  boolean
    )
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_now          timestamptz := pg_catalog.now();
    v_session_id   uuid;
    v_owner_id     uuid;
    v_email        text;
    v_venue_id     uuid;
    v_expires_at   timestamptz;
    v_abs_expires  timestamptz;
    v_last_seen_at timestamptz;
    v_new_expires  timestamptz;
    v_refreshed    boolean := false;
BEGIN
    SELECT s.id, s.owner_id, o.email, v.id, s.expires_at, s.absolute_expires_at, s.last_seen_at
      INTO v_session_id, v_owner_id, v_email, v_venue_id, v_expires_at, v_abs_expires, v_last_seen_at
      FROM public.owner_sessions s
      JOIN public.owners o ON o.id = s.owner_id
      LEFT JOIN public.venues v ON v.owner_id = o.id
     WHERE s.token_hash = p_token_hash
       AND s.expires_at > v_now
       AND s.absolute_expires_at > v_now;

    IF v_session_id IS NULL THEN
        RETURN;
    END IF;

    IF v_last_seen_at < v_now - INTERVAL '1 hour' THEN
        v_new_expires := LEAST(v_now + INTERVAL '7 days', v_abs_expires);
        UPDATE public.owner_sessions s
           SET last_seen_at = v_now,
               expires_at   = v_new_expires
         WHERE s.id = v_session_id;
        v_refreshed := v_new_expires > v_expires_at;
        v_expires_at := v_new_expires;
    END IF;

    RETURN QUERY SELECT v_session_id, v_owner_id, v_email, v_venue_id, v_expires_at, v_refreshed;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.authenticate_owner_session(bytea) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.authenticate_owner_session(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.authenticate_owner_session(bytea) TO app_user;

-- +goose StatementBegin
CREATE FUNCTION app_sys.revoke_owner_session(p_token_hash bytea)
    RETURNS void
    LANGUAGE sql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
    DELETE FROM public.owner_sessions
     WHERE token_hash = p_token_hash
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.revoke_owner_session(bytea) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.revoke_owner_session(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.revoke_owner_session(bytea) TO app_user;

-- +goose Down
DROP FUNCTION app_sys.revoke_owner_session(bytea);
DROP FUNCTION app_sys.authenticate_owner_session(bytea);
DROP FUNCTION app_sys.create_owner_session(uuid, uuid, text, bytea, timestamptz, timestamptz);
DROP FUNCTION app_sys.lookup_owner_by_email(text);
DROP FUNCTION app_sys.reset_owner_password(text, text);
DROP FUNCTION app_sys.create_owner(uuid, text, text);

ALTER TABLE public.venues
    DROP CONSTRAINT venues_owner_id_key,
    DROP CONSTRAINT venues_owner_id_fkey,
    DROP COLUMN owner_id;

DROP TABLE public.owner_sessions;
DROP TABLE public.owners;
