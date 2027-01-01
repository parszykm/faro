-- Live call queue and revocable bar-tablet access (S-03).
--
-- Security model:
--   * public.active_calls is tenant data: app_user may SELECT and INSERT only
--     inside its own venue. The composite foreign key (lamp_id, venue_id)
--     makes a call for another venue's lamp, or for an unpaired lamp,
--     impossible even if application code passes the wrong pair.
--   * public.bar_pairing_codes is reachable only through app_sys functions
--     (zero grants and zero policies for app_user).
--   * public.bar_sessions is written only through app_sys functions. app_user
--     may list and delete its own venue's sessions, with column-level SELECT
--     that never includes token_hash.
--   * app_definer may now read lamps.device_secret_hash, only so that
--     app_sys.authenticate_device can resolve a lamp. app_user still cannot.
--
-- Expand-only: the previous binary does not use any of these objects.

-- +goose Up
ALTER TABLE public.lamps
    ADD CONSTRAINT lamps_id_venue_id_key UNIQUE (id, venue_id);

GRANT SELECT (device_secret_hash) ON public.lamps TO app_definer;

-- dismissed_at stays NULL until call dismissal ships; every index and the
-- one-active-call-per-lamp rule already account for it.
CREATE TABLE public.active_calls (
    id           uuid        PRIMARY KEY,
    venue_id     uuid        NOT NULL,
    lamp_id      uuid        NOT NULL,
    called_at    timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    dismissed_at timestamptz NULL,
    CONSTRAINT active_calls_lamp_venue_fkey
        FOREIGN KEY (lamp_id, venue_id) REFERENCES public.lamps (id, venue_id)
);

CREATE UNIQUE INDEX active_calls_lamp_active_key
    ON public.active_calls (lamp_id)
    WHERE dismissed_at IS NULL;
CREATE INDEX active_calls_venue_fifo_idx
    ON public.active_calls (venue_id, called_at ASC, created_at ASC, id ASC)
    WHERE dismissed_at IS NULL;
CREATE INDEX active_calls_lamp_dismissed_idx
    ON public.active_calls (lamp_id, dismissed_at DESC)
    WHERE dismissed_at IS NOT NULL;

ALTER TABLE public.active_calls ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.active_calls FORCE ROW LEVEL SECURITY;

CREATE POLICY active_calls_tenant_select ON public.active_calls
    FOR SELECT
    TO app_user
    USING (venue_id = public.app_current_venue_id());

CREATE POLICY active_calls_tenant_insert ON public.active_calls
    FOR INSERT
    TO app_user
    WITH CHECK (venue_id = public.app_current_venue_id());

GRANT SELECT, INSERT ON public.active_calls TO app_user;

-- At most one unused pairing code per venue; only its SHA-256 is stored.
CREATE TABLE public.bar_pairing_codes (
    id         uuid        PRIMARY KEY,
    venue_id   uuid        NOT NULL UNIQUE REFERENCES public.venues (id) ON DELETE CASCADE,
    code_hash  bytea       NOT NULL UNIQUE CHECK (octet_length(code_hash) = 32),
    label      text        CHECK (label = btrim(label) AND length(label) BETWEEN 1 AND 40),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

ALTER TABLE public.bar_pairing_codes ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.bar_pairing_codes FORCE ROW LEVEL SECURITY;

CREATE POLICY bar_pairing_codes_definer_select ON public.bar_pairing_codes
    FOR SELECT
    TO app_definer
    USING (true);

CREATE POLICY bar_pairing_codes_definer_insert ON public.bar_pairing_codes
    FOR INSERT
    TO app_definer
    WITH CHECK (true);

CREATE POLICY bar_pairing_codes_definer_update ON public.bar_pairing_codes
    FOR UPDATE
    TO app_definer
    USING (true)
    WITH CHECK (true);

CREATE POLICY bar_pairing_codes_definer_delete ON public.bar_pairing_codes
    FOR DELETE
    TO app_definer
    USING (true);

GRANT SELECT, INSERT, UPDATE, DELETE ON public.bar_pairing_codes TO app_definer;

CREATE TABLE public.bar_sessions (
    id                  uuid        PRIMARY KEY,
    venue_id            uuid        NOT NULL REFERENCES public.venues (id) ON DELETE CASCADE,
    token_hash          bytea       NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    label               text        CHECK (label = btrim(label) AND length(label) BETWEEN 1 AND 40),
    created_at          timestamptz NOT NULL DEFAULT now(),
    expires_at          timestamptz NOT NULL,
    absolute_expires_at timestamptz NOT NULL CHECK (absolute_expires_at >= expires_at),
    last_seen_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX bar_sessions_venue_id_created_at_idx ON public.bar_sessions (venue_id, created_at DESC);
CREATE INDEX bar_sessions_expires_at_idx          ON public.bar_sessions (expires_at);

ALTER TABLE public.bar_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.bar_sessions FORCE ROW LEVEL SECURITY;

CREATE POLICY bar_sessions_tenant_select ON public.bar_sessions
    FOR SELECT
    TO app_user
    USING (venue_id = public.app_current_venue_id());

CREATE POLICY bar_sessions_tenant_delete ON public.bar_sessions
    FOR DELETE
    TO app_user
    USING (venue_id = public.app_current_venue_id());

CREATE POLICY bar_sessions_definer_select ON public.bar_sessions
    FOR SELECT
    TO app_definer
    USING (true);

CREATE POLICY bar_sessions_definer_insert ON public.bar_sessions
    FOR INSERT
    TO app_definer
    WITH CHECK (true);

CREATE POLICY bar_sessions_definer_update ON public.bar_sessions
    FOR UPDATE
    TO app_definer
    USING (true)
    WITH CHECK (true);

CREATE POLICY bar_sessions_definer_delete ON public.bar_sessions
    FOR DELETE
    TO app_definer
    USING (true);

GRANT SELECT (id, venue_id, label, created_at, expires_at, last_seen_at) ON public.bar_sessions TO app_user;
GRANT DELETE ON public.bar_sessions TO app_user;
GRANT SELECT, INSERT, UPDATE, DELETE ON public.bar_sessions TO app_definer;

-- Runtime functions (EXECUTE granted exclusively to app_user).

-- Returns no row for an unknown secret and a NULL venue_id for a registered
-- lamp that is not paired yet.
-- +goose StatementBegin
CREATE FUNCTION app_sys.authenticate_device(p_secret_hash bytea)
    RETURNS TABLE (
        lamp_id  uuid,
        venue_id uuid
    )
    LANGUAGE sql
    STABLE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
    SELECT l.id, l.venue_id
      FROM public.lamps AS l
     WHERE l.device_secret_hash = p_secret_hash
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.authenticate_device(bytea) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.authenticate_device(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.authenticate_device(bytea) TO app_user;

-- Replaces the venue's previous code, if any. A single upsert (rather than
-- DELETE + INSERT) lets two simultaneous requests both succeed: the last one
-- wins and the earlier code stops working.
-- +goose StatementBegin
CREATE FUNCTION app_sys.create_bar_pairing_code(
    p_id         uuid,
    p_code_hash  bytea,
    p_label      text,
    p_expires_at timestamptz
)
    RETURNS void
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_venue_id uuid := public.app_current_venue_id();
BEGIN
    IF v_venue_id IS NULL THEN
        RAISE EXCEPTION 'create_bar_pairing_code requires an active venue context'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    INSERT INTO public.bar_pairing_codes AS c (id, venue_id, code_hash, label, expires_at)
    VALUES (p_id, v_venue_id, p_code_hash, p_label, p_expires_at)
    ON CONFLICT (venue_id) DO UPDATE
       SET id         = EXCLUDED.id,
           code_hash  = EXCLUDED.code_hash,
           label      = EXCLUDED.label,
           created_at = EXCLUDED.created_at,
           expires_at = EXCLUDED.expires_at;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.create_bar_pairing_code(uuid, bytea, text, timestamptz) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.create_bar_pairing_code(uuid, bytea, text, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.create_bar_pairing_code(uuid, bytea, text, timestamptz) TO app_user;

-- Single use: the DELETE takes the row lock, so of two concurrent exchanges
-- only one gets the row back and creates a session.
-- +goose StatementBegin
CREATE FUNCTION app_sys.exchange_bar_pairing_code(
    p_code_hash           bytea,
    p_session_id          uuid,
    p_token_hash          bytea,
    p_expires_at          timestamptz,
    p_absolute_expires_at timestamptz
)
    RETURNS TABLE (
        venue_id   uuid,
        venue_name text,
        label      text
    )
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_now      timestamptz := pg_catalog.now();
    v_venue_id uuid;
    v_label    text;
BEGIN
    DELETE FROM public.bar_pairing_codes AS c
     WHERE c.code_hash = p_code_hash
       AND c.expires_at > v_now
    RETURNING c.venue_id, c.label INTO v_venue_id, v_label;

    IF v_venue_id IS NULL THEN
        RETURN;
    END IF;

    DELETE FROM public.bar_sessions AS s
     WHERE s.venue_id = v_venue_id
       AND (s.expires_at <= v_now OR s.absolute_expires_at <= v_now);

    INSERT INTO public.bar_sessions (id, venue_id, token_hash, label, expires_at, absolute_expires_at)
    VALUES (p_session_id, v_venue_id, p_token_hash, v_label, p_expires_at, p_absolute_expires_at);

    RETURN QUERY
        SELECT v.id, v.name, v_label
          FROM public.venues AS v
         WHERE v.id = v_venue_id;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.exchange_bar_pairing_code(bytea, uuid, bytea, timestamptz, timestamptz) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.exchange_bar_pairing_code(bytea, uuid, bytea, timestamptz, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.exchange_bar_pairing_code(bytea, uuid, bytea, timestamptz, timestamptz) TO app_user;

-- +goose StatementBegin
CREATE FUNCTION app_sys.authenticate_bar_session(p_token_hash bytea)
    RETURNS TABLE (
        session_id uuid,
        venue_id   uuid,
        venue_name text,
        label      text,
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
    v_venue_id     uuid;
    v_venue_name   text;
    v_label        text;
    v_expires_at   timestamptz;
    v_abs_expires  timestamptz;
    v_last_seen_at timestamptz;
    v_new_expires  timestamptz;
    v_refreshed    boolean := false;
BEGIN
    SELECT s.id, s.venue_id, v.name, s.label, s.expires_at, s.absolute_expires_at, s.last_seen_at
      INTO v_session_id, v_venue_id, v_venue_name, v_label, v_expires_at, v_abs_expires, v_last_seen_at
      FROM public.bar_sessions AS s
      JOIN public.venues AS v ON v.id = s.venue_id
     WHERE s.token_hash = p_token_hash
       AND s.expires_at > v_now
       AND s.absolute_expires_at > v_now;

    IF v_session_id IS NULL THEN
        RETURN;
    END IF;

    IF v_last_seen_at < v_now - INTERVAL '1 hour' THEN
        v_new_expires := LEAST(v_now + INTERVAL '30 days', v_abs_expires);
        UPDATE public.bar_sessions AS s
           SET last_seen_at = v_now,
               expires_at   = v_new_expires
         WHERE s.id = v_session_id;
        -- Revoked between the SELECT and the UPDATE.
        IF NOT FOUND THEN
            RETURN;
        END IF;
        v_refreshed := v_new_expires > v_expires_at;
        v_expires_at := v_new_expires;
    END IF;

    RETURN QUERY SELECT v_session_id, v_venue_id, v_venue_name, v_label, v_expires_at, v_refreshed;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.authenticate_bar_session(bytea) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.authenticate_bar_session(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.authenticate_bar_session(bytea) TO app_user;

-- +goose Down
DROP FUNCTION app_sys.authenticate_bar_session(bytea);
DROP FUNCTION app_sys.exchange_bar_pairing_code(bytea, uuid, bytea, timestamptz, timestamptz);
DROP FUNCTION app_sys.create_bar_pairing_code(uuid, bytea, text, timestamptz);
DROP FUNCTION app_sys.authenticate_device(bytea);

DROP TABLE public.bar_sessions;
DROP TABLE public.bar_pairing_codes;
DROP TABLE public.active_calls;

REVOKE SELECT (device_secret_hash) ON public.lamps FROM app_definer;
ALTER TABLE public.lamps DROP CONSTRAINT lamps_id_venue_id_key;
