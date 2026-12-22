-- Make app_current_venue_id() inlinable.
--
-- A SQL function with a SET clause is never inlined, so every call saved and
-- restored search_path; in sequential-scan policy filters that ran per row.
-- A SQL-standard body (RETURN ...) is parsed and bound when the function is
-- created, so it is immune to the caller's search_path without a SET clause,
-- and the planner can inline it into policy predicates. Grants, owner and the
-- policies that reference the function are preserved by CREATE OR REPLACE.

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.app_current_venue_id()
    RETURNS uuid
    LANGUAGE sql
    STABLE
    SECURITY INVOKER
    RETURN NULLIF(pg_catalog.current_setting('app.current_venue_id', true), '')::uuid;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.app_current_venue_id()
    RETURNS uuid
    LANGUAGE sql
    STABLE
    SECURITY INVOKER
    SET search_path = pg_catalog
AS $$
    SELECT NULLIF(current_setting('app.current_venue_id', true), '')::uuid
$$;
-- +goose StatementEnd
