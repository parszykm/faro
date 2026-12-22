package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/parszykm/faro/internal/dbtest"
)

func TestCatalog_Clean(t *testing.T) {
	cases := []struct {
		name string
		opts []dbtest.Option
	}{
		{name: "production_schema"},
		{name: "with_isolation_fixture", opts: []dbtest.Option{dbtest.WithIsolationFixture()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := dbtest.New(t, tc.opts...)
			violations, err := dbtest.CatalogViolations(context.Background(), env.Admin)
			if err != nil {
				t.Fatalf("CatalogViolations: %v", err)
			}
			if len(violations) > 0 {
				t.Fatalf("schema has %d isolation violation(s):\n  %s", len(violations), strings.Join(violations, "\n  "))
			}
		})
	}
}

// TestCatalog_DetectsViolations injects one violation per rule into a
// throwaway database and asserts the checker names each offending object.
// Role-level rules are not mutated here: roles are cluster-wide and would
// break tests running in parallel packages.
func TestCatalog_DetectsViolations(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()

	_, err := env.Admin.Exec(ctx, `
		CREATE TABLE public.bad_not_forced (venue_id uuid);
		ALTER TABLE public.bad_not_forced ENABLE ROW LEVEL SECURITY;
		CREATE POLICY bad_not_forced_p ON public.bad_not_forced TO app_user
		    USING (venue_id = app_current_venue_id());

		CREATE TABLE public.bad_permissive (venue_id uuid);
		ALTER TABLE public.bad_permissive ENABLE ROW LEVEL SECURITY;
		ALTER TABLE public.bad_permissive FORCE ROW LEVEL SECURITY;
		CREATE POLICY bad_permissive_p ON public.bad_permissive TO app_user USING (true);

		CREATE TABLE public.bad_insert_check (venue_id uuid);
		ALTER TABLE public.bad_insert_check ENABLE ROW LEVEL SECURITY;
		ALTER TABLE public.bad_insert_check FORCE ROW LEVEL SECURITY;
		CREATE POLICY bad_insert_check_p ON public.bad_insert_check FOR INSERT TO app_user
		    WITH CHECK (true);

		CREATE TABLE app_sys.bad_outside_public (id int);
		GRANT SELECT ON app_sys.bad_outside_public TO app_user;

		CREATE VIEW public.bad_owner_view AS SELECT id, name FROM public.venues;
		GRANT SELECT ON public.bad_owner_view TO app_user;

		CREATE MATERIALIZED VIEW public.bad_matview AS SELECT id FROM public.venues;
		GRANT SELECT ON public.bad_matview TO app_user;

		CREATE FUNCTION app_sys.bad_temp_first(p text) RETURNS int
		    LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, public AS 'SELECT 1';
		ALTER FUNCTION app_sys.bad_temp_first(text) OWNER TO app_definer;
		REVOKE ALL ON FUNCTION app_sys.bad_temp_first(text) FROM PUBLIC;

		-- Compliant objects: must not be reported.
		CREATE TABLE public.ok_tenant (venue_id uuid);
		ALTER TABLE public.ok_tenant ENABLE ROW LEVEL SECURITY;
		ALTER TABLE public.ok_tenant FORCE ROW LEVEL SECURITY;
		CREATE POLICY ok_tenant_p ON public.ok_tenant FOR ALL TO app_user
		    USING (venue_id = app_current_venue_id());

		CREATE VIEW public.ok_invoker_view WITH (security_invoker = true) AS
		    SELECT id, name FROM public.venues;
		GRANT SELECT ON public.ok_invoker_view TO app_user;

		CREATE FUNCTION app_sys.ok_definer() RETURNS int
		    LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS 'SELECT 1';
		ALTER FUNCTION app_sys.ok_definer() OWNER TO app_definer;
		REVOKE ALL ON FUNCTION app_sys.ok_definer() FROM PUBLIC;

		CREATE TABLE public.bad_no_policy (id int);
		ALTER TABLE public.bad_no_policy ENABLE ROW LEVEL SECURITY;
		ALTER TABLE public.bad_no_policy FORCE ROW LEVEL SECURITY;

		CREATE TABLE public.bad_public_policy (id int);
		ALTER TABLE public.bad_public_policy ENABLE ROW LEVEL SECURITY;
		ALTER TABLE public.bad_public_policy FORCE ROW LEVEL SECURITY;
		CREATE POLICY bad_public_p ON public.bad_public_policy USING (true);

		CREATE FUNCTION app_sys.bad_no_search_path() RETURNS int
		    LANGUAGE sql SECURITY DEFINER AS 'SELECT 1';
		ALTER FUNCTION app_sys.bad_no_search_path() OWNER TO app_definer;
		REVOKE ALL ON FUNCTION app_sys.bad_no_search_path() FROM PUBLIC;

		CREATE FUNCTION app_sys.bad_public_execute() RETURNS int
		    LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog AS 'SELECT 1';
		ALTER FUNCTION app_sys.bad_public_execute() OWNER TO app_definer;
		GRANT EXECUTE ON FUNCTION app_sys.bad_public_execute() TO PUBLIC;
	`)
	if err != nil {
		t.Fatalf("inject violations: %v", err)
	}

	violations, err := dbtest.CatalogViolations(ctx, env.Admin)
	if err != nil {
		t.Fatalf("CatalogViolations: %v", err)
	}

	want := []struct{ object, problem string }{
		{"public.bad_not_forced", "not forced"},
		{"public.bad_no_policy", "no policies"},
		{"public.bad_public_policy", "PUBLIC"},
		{"app_sys.bad_no_search_path()", "search_path"},
		{"app_sys.bad_public_execute()", "EXECUTE granted to PUBLIC"},
		{"public.bad_permissive", "USING does not reference app_current_venue_id()"},
		{"public.bad_insert_check", "WITH CHECK does not reference app_current_venue_id()"},
		{"app_sys.bad_outside_public", "row level security is not enabled"},
		{"public.bad_owner_view", "security_invoker"},
		{"public.bad_matview", "must not be readable by app_user"},
		{"app_sys.bad_temp_first(p text)", "pg_temp last"},
	}
	for _, w := range want {
		if !containsViolation(violations, w.object, w.problem) {
			t.Errorf("no violation naming %s (%q); got:\n  %s", w.object, w.problem, strings.Join(violations, "\n  "))
		}
	}
	for _, ok := range []string{"public.ok_tenant", "public.ok_invoker_view", "app_sys.ok_definer()"} {
		for _, v := range violations {
			if strings.Contains(v, ok) {
				t.Errorf("compliant object %s reported: %s", ok, v)
			}
		}
	}
}

func containsViolation(violations []string, object, problem string) bool {
	for _, v := range violations {
		if strings.Contains(v, object) && strings.Contains(v, problem) {
			return true
		}
	}
	return false
}
