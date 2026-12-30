-- Lamp registry, one-venue-per-lamp ownership, and pairing/registration
-- SECURITY DEFINER functions (S-02).
--
-- Security model:
--   * public.lamps has ENABLE + FORCE RLS.
--   * app_user receives column-level SELECT (never device_secret_hash) scoped
--     strictly to venue_id = public.app_current_venue_id(). Direct INSERT,
--     UPDATE, and DELETE by app_user are denied.
--   * app_definer receives least-privilege column-level SELECT, INSERT (only
--     unpaired rows: venue_id IS NULL), and UPDATE (only into the caller's
--     active venue: venue_id = public.app_current_venue_id()).
--   * app_sys.register_lamp is executable by app_migrator only (operator CLI).
--   * app_sys.pair_lamp is executable by app_user only, derives the venue
--     solely from public.app_current_venue_id(), and serializes concurrent
--     pairing with FOR UPDATE.

-- +goose Up
GRANT EXECUTE ON FUNCTION public.app_current_venue_id() TO app_definer;

CREATE TABLE public.lamps (
    id                 uuid        PRIMARY KEY,
    pairing_code       text        NOT NULL
                                   CONSTRAINT lamps_pairing_code_key UNIQUE
                                   CHECK (pairing_code ~ '^[0-9A-HJKMNP-TV-Z]{8}$'),
    device_secret_hash bytea       NOT NULL UNIQUE
                                   CHECK (octet_length(device_secret_hash) = 32),
    venue_id           uuid        NULL REFERENCES public.venues (id),
    name               text        CHECK (name = btrim(name) AND length(name) BETWEEN 1 AND 40),
    description        text        CHECK (description = btrim(description) AND length(description) BETWEEN 1 AND 200),
    created_at         timestamptz NOT NULL DEFAULT now(),
    paired_at          timestamptz,
    CONSTRAINT lamps_pairing_state_check CHECK (
        (venue_id IS NULL AND name IS NULL AND description IS NULL AND paired_at IS NULL)
        OR (venue_id IS NOT NULL AND name IS NOT NULL AND paired_at IS NOT NULL)
    )
);

CREATE UNIQUE INDEX lamps_venue_id_name_key
    ON public.lamps (venue_id, lower(name COLLATE pg_catalog.pg_c_utf8));

ALTER TABLE public.lamps ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.lamps FORCE ROW LEVEL SECURITY;

CREATE POLICY lamps_tenant_select ON public.lamps
    FOR SELECT
    TO app_user
    USING (venue_id = public.app_current_venue_id());

CREATE POLICY lamps_definer_select ON public.lamps
    FOR SELECT
    TO app_definer
    USING (true);

CREATE POLICY lamps_definer_insert ON public.lamps
    FOR INSERT
    TO app_definer
    WITH CHECK (venue_id IS NULL);

CREATE POLICY lamps_definer_update ON public.lamps
    FOR UPDATE
    TO app_definer
    USING (true)
    WITH CHECK (venue_id = public.app_current_venue_id());

GRANT SELECT (id, pairing_code, venue_id, name, description, paired_at) ON public.lamps TO app_user;
GRANT SELECT (id, pairing_code, venue_id, name) ON public.lamps TO app_definer;
GRANT INSERT (id, pairing_code, device_secret_hash) ON public.lamps TO app_definer;
GRANT UPDATE (venue_id, name, description, paired_at) ON public.lamps TO app_definer;

-- Operator-only registration function (EXECUTE granted exclusively to app_migrator).

-- +goose StatementBegin
CREATE FUNCTION app_sys.register_lamp(
    p_id                 uuid,
    p_pairing_code       text,
    p_device_secret_hash bytea
)
    RETURNS boolean
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    INSERT INTO public.lamps (id, pairing_code, device_secret_hash)
    VALUES (p_id, p_pairing_code, p_device_secret_hash)
    ON CONFLICT (pairing_code) DO NOTHING;

    RETURN FOUND;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.register_lamp(uuid, text, bytea) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.register_lamp(uuid, text, bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.register_lamp(uuid, text, bytea) TO app_migrator;

-- Runtime pairing function (EXECUTE granted exclusively to app_user).

-- +goose StatementBegin
CREATE FUNCTION app_sys.pair_lamp(
    p_pairing_code text,
    p_name         text,
    p_description  text
)
    RETURNS TABLE (
        outcome      text,
        lamp_id      uuid,
        current_name text
    )
    LANGUAGE plpgsql
    VOLATILE
    SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
    v_venue_id     uuid := public.app_current_venue_id();
    v_lamp_id      uuid;
    v_lamp_venue   uuid;
    v_current_name text;
BEGIN
    IF v_venue_id IS NULL THEN
        RAISE EXCEPTION 'pair_lamp requires an active venue context'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    SELECT l.id, l.venue_id, l.name
      INTO v_lamp_id, v_lamp_venue, v_current_name
      FROM public.lamps l
     WHERE l.pairing_code = p_pairing_code
       FOR UPDATE;

    IF v_lamp_id IS NULL THEN
        RETURN QUERY SELECT 'unknown_code'::text, NULL::uuid, NULL::text;
        RETURN;
    END IF;

    IF v_lamp_venue = v_venue_id THEN
        RETURN QUERY SELECT 'already_paired'::text, v_lamp_id, v_current_name;
        RETURN;
    END IF;

    IF v_lamp_venue IS NOT NULL THEN
        RETURN QUERY SELECT 'paired_elsewhere'::text, NULL::uuid, NULL::text;
        RETURN;
    END IF;

    UPDATE public.lamps l
       SET venue_id    = v_venue_id,
           name        = p_name,
           description = p_description,
           paired_at   = pg_catalog.now()
     WHERE l.id = v_lamp_id;

    RETURN QUERY SELECT 'paired'::text, v_lamp_id, p_name;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION app_sys.pair_lamp(text, text, text) OWNER TO app_definer;
REVOKE ALL ON FUNCTION app_sys.pair_lamp(text, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_sys.pair_lamp(text, text, text) TO app_user;

-- +goose Down
DROP FUNCTION app_sys.pair_lamp(text, text, text);
DROP FUNCTION app_sys.register_lamp(uuid, text, bytea);
DROP TABLE public.lamps;
REVOKE EXECUTE ON FUNCTION public.app_current_venue_id() FROM app_definer;
