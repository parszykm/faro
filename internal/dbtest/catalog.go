package dbtest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// CatalogAllowlist lists tables (schema-qualified) exempt from the RLS rule.
// Adding an entry is a deliberate, reviewable act: the table must never hold
// tenant data and app_user must have no grants on it.
var CatalogAllowlist = []string{"public.goose_db_version"}

// PolicyAllowlist lists policies ("schema.table.policy") that apply to
// app_user without referencing app_current_venue_id(). Adding an entry is a
// deliberate, reviewable act.
var PolicyAllowlist = []string{}

// Querier is satisfied by *pgx.Conn, *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// userSchemas restricts a pg_namespace alias n to non-system schemas.
// Names starting with pg_ are reserved (pg_catalog, pg_toast, pg_temp_N).
const userSchemas = `n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'`

// CatalogViolations inspects the system catalog of the database q is
// connected to (as a superuser) and returns one human-readable line per
// isolation rule violation. An empty result means the schema is clean.
//
// Rules (all non-system schemas):
//  1. Every ordinary or partitioned table has row level security enabled
//     and forced, and at least one policy (except CatalogAllowlist).
//     Foreign tables are not allowed.
//  2. No policy applies to PUBLIC.
//  3. Every policy that applies to app_user references app_current_venue_id()
//     in USING (SELECT/UPDATE/DELETE/ALL) and in its effective WITH CHECK
//     (INSERT/UPDATE/ALL), except PolicyAllowlist.
//  4. Views are created WITH (security_invoker = true); materialized views
//     are not readable by app_user. Both otherwise run with their owner's
//     rights and bypass the caller's RLS.
//  5. app_user is not superuser/BYPASSRLS/CREATEROLE, owns no relations,
//     functions or schemas, and holds no role memberships at all.
//  6. app_definer is NOLOGIN and not superuser/BYPASSRLS/CREATEROLE.
//  7. Every SECURITY DEFINER function lives in app_sys, is owned by
//     app_definer, pins search_path with pg_temp last (or empty), and grants
//     no EXECUTE to PUBLIC.
func CatalogViolations(ctx context.Context, q Querier) ([]string, error) {
	checks := []func(context.Context, Querier) ([]string, error){
		tableRLSViolations,
		publicPolicyViolations,
		appUserPolicyViolations,
		viewViolations,
		roleViolations,
		definerFunctionViolations,
	}
	var out []string
	for _, check := range checks {
		v, err := check(ctx, q)
		if err != nil {
			return nil, err
		}
		out = append(out, v...)
	}
	return out, nil
}

func tableRLSViolations(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT n.nspname || '.' || c.relname, c.relkind::text,
		       c.relrowsecurity, c.relforcerowsecurity,
		       (SELECT count(*) FROM pg_policy p WHERE p.polrelid = c.oid)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE `+userSchemas+`
		  AND c.relkind IN ('r', 'p', 'f')
		  AND n.nspname || '.' || c.relname <> ALL ($1)
		ORDER BY 1`, CatalogAllowlist)
	if err != nil {
		return nil, fmt.Errorf("catalog: tables: %w", err)
	}
	var out []string
	var (
		name, kind      string
		enabled, forced bool
		policies        int64
	)
	_, err = pgx.ForEachRow(rows, []any{&name, &kind, &enabled, &forced, &policies}, func() error {
		if kind == "f" {
			out = append(out, fmt.Sprintf("foreign table %s: foreign tables are not allowed", name))
			return nil
		}
		if !enabled {
			out = append(out, fmt.Sprintf("table %s: row level security is not enabled", name))
		}
		if !forced {
			out = append(out, fmt.Sprintf("table %s: row level security is not forced", name))
		}
		if policies == 0 {
			out = append(out, fmt.Sprintf("table %s: has no policies", name))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: tables: %w", err)
	}
	return out, nil
}

func publicPolicyViolations(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT n.nspname || '.' || c.relname, p.polname
		FROM pg_policy p
		JOIN pg_class c ON c.oid = p.polrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE `+userSchemas+`
		  AND 0 = ANY (p.polroles)
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("catalog: policies: %w", err)
	}
	var out []string
	var table, policy string
	_, err = pgx.ForEachRow(rows, []any{&table, &policy}, func() error {
		out = append(out, fmt.Sprintf("policy %s on table %s: applies to PUBLIC (name a role)", policy, table))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: policies: %w", err)
	}
	return out, nil
}

// appUserPolicyViolations is a textual check: it proves the tenant
// predicate is referenced, not that the expression is correct. The
// cross-venue tests prove behaviour; this catches the obvious USING (true).
func appUserPolicyViolations(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT n.nspname || '.' || c.relname, p.polname, p.polcmd::text,
		       COALESCE(pg_get_expr(p.polqual, p.polrelid), ''),
		       COALESCE(pg_get_expr(p.polwithcheck, p.polrelid), '')
		FROM pg_policy p
		JOIN pg_class c ON c.oid = p.polrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE `+userSchemas+`
		  AND (SELECT oid FROM pg_roles WHERE rolname = 'app_user') = ANY (p.polroles)
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("catalog: app_user policies: %w", err)
	}
	const predicate = "app_current_venue_id()"
	var out []string
	var table, policy, cmd, using, check string
	_, err = pgx.ForEachRow(rows, []any{&table, &policy, &cmd, &using, &check}, func() error {
		if slices.Contains(PolicyAllowlist, table+"."+policy) {
			return nil
		}
		// polcmd: * = ALL, r = SELECT, a = INSERT, w = UPDATE, d = DELETE.
		// ALL and UPDATE fall back to USING when WITH CHECK is omitted.
		if check == "" && (cmd == "*" || cmd == "w") {
			check = using
		}
		if strings.ContainsAny(cmd, "*rwd") && !strings.Contains(using, predicate) {
			out = append(out, fmt.Sprintf("policy %s on table %s: applies to app_user but USING does not reference %s", policy, table, predicate))
		}
		if strings.ContainsAny(cmd, "*aw") && !strings.Contains(check, predicate) {
			out = append(out, fmt.Sprintf("policy %s on table %s: applies to app_user but WITH CHECK does not reference %s", policy, table, predicate))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: app_user policies: %w", err)
	}
	return out, nil
}

func viewViolations(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT n.nspname || '.' || c.relname, c.relkind::text,
		       COALESCE(EXISTS (
		           SELECT 1 FROM unnest(c.reloptions) AS o(opt)
		           WHERE lower(o.opt) IN ('security_invoker=true', 'security_invoker=on',
		                                  'security_invoker=1', 'security_invoker=yes')
		       ), false),
		       CASE WHEN EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'app_user')
		            THEN has_table_privilege('app_user', c.oid, 'SELECT')
		            ELSE false END
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE `+userSchemas+`
		  AND c.relkind IN ('v', 'm')
		ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("catalog: views: %w", err)
	}
	var out []string
	var (
		name, kind                string
		invoker, readableByAppUsr bool
	)
	_, err = pgx.ForEachRow(rows, []any{&name, &kind, &invoker, &readableByAppUsr}, func() error {
		switch {
		case kind == "v" && !invoker:
			out = append(out, fmt.Sprintf("view %s: must be created WITH (security_invoker = true); owner-rights views bypass the caller's RLS", name))
		case kind == "m" && readableByAppUsr:
			out = append(out, fmt.Sprintf("materialized view %s: must not be readable by app_user; it stores rows read with its owner's rights", name))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: views: %w", err)
	}
	return out, nil
}

func roleViolations(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT r.name
		FROM unnest(ARRAY['app_user', 'app_definer', 'app_migrator']) AS r(name)
		WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = r.name)`)
	if err != nil {
		return nil, fmt.Errorf("catalog: roles: %w", err)
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("catalog: roles: %w", err)
	}
	if len(missing) > 0 {
		return []string{"roles missing: " + strings.Join(missing, ", ")}, nil
	}

	rows, err = q.Query(ctx, `
		SELECT
		    u.rolsuper, u.rolbypassrls, u.rolcreaterole,
		    (SELECT count(*) FROM pg_class     WHERE relowner  = u.oid),
		    (SELECT count(*) FROM pg_proc      WHERE proowner  = u.oid),
		    (SELECT count(*) FROM pg_namespace WHERE nspowner  = u.oid),
		    ARRAY(SELECT g.rolname::text
		          FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
		          WHERE m.member = u.oid ORDER BY 1),
		    d.rolcanlogin, d.rolsuper, d.rolbypassrls, d.rolcreaterole
		FROM pg_roles u, pg_roles d
		WHERE u.rolname = 'app_user' AND d.rolname = 'app_definer'`)
	if err != nil {
		return nil, fmt.Errorf("catalog: roles: %w", err)
	}
	var (
		uSuper, uBypass, uCreateRole       bool
		uRels, uFuncs, uSchemas            int64
		uMemberOf                          []string
		dLogin, dSuper, dBypass, dCreateRl bool
	)
	_, err = pgx.CollectExactlyOneRow(rows, func(r pgx.CollectableRow) (struct{}, error) {
		return struct{}{}, r.Scan(&uSuper, &uBypass, &uCreateRole, &uRels, &uFuncs, &uSchemas,
			&uMemberOf, &dLogin, &dSuper, &dBypass, &dCreateRl)
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: roles: %w", err)
	}

	var out []string
	add := func(cond bool, msg string) {
		if cond {
			out = append(out, msg)
		}
	}
	add(uSuper, "role app_user: is SUPERUSER")
	add(uBypass, "role app_user: has BYPASSRLS")
	add(uCreateRole, "role app_user: has CREATEROLE")
	add(uRels > 0, fmt.Sprintf("role app_user: owns %d relation(s)", uRels))
	add(uFuncs > 0, fmt.Sprintf("role app_user: owns %d function(s)", uFuncs))
	add(uSchemas > 0, fmt.Sprintf("role app_user: owns %d schema(s)", uSchemas))
	for _, role := range uMemberOf {
		out = append(out, fmt.Sprintf("role app_user: is a member of %s (app_user must hold no role memberships)", role))
	}
	add(dLogin, "role app_definer: has LOGIN")
	add(dSuper, "role app_definer: is SUPERUSER")
	add(dBypass, "role app_definer: has BYPASSRLS")
	add(dCreateRl, "role app_definer: has CREATEROLE")
	return out, nil
}

func definerFunctionViolations(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT
		    n.nspname,
		    p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ')',
		    pg_get_userbyid(p.proowner),
		    (SELECT substr(c.setting, length('search_path=') + 1)
		     FROM unnest(p.proconfig) AS c(setting)
		     WHERE c.setting LIKE 'search\_path=%'
		     LIMIT 1),
		    has_function_privilege('public', p.oid, 'EXECUTE')
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE p.prosecdef
		  AND `+userSchemas+`
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("catalog: functions: %w", err)
	}
	var out []string
	var (
		schema, fn, owner string
		searchPath        *string
		publicExecute     bool
	)
	_, err = pgx.ForEachRow(rows, []any{&schema, &fn, &owner, &searchPath, &publicExecute}, func() error {
		name := schema + "." + fn
		if schema != "app_sys" {
			out = append(out, fmt.Sprintf("function %s: SECURITY DEFINER outside schema app_sys", name))
		}
		if owner != "app_definer" {
			out = append(out, fmt.Sprintf("function %s: SECURITY DEFINER owned by %s, not app_definer", name, owner))
		}
		switch {
		case searchPath == nil:
			out = append(out, fmt.Sprintf("function %s: SECURITY DEFINER without pinned search_path", name))
		case !safeSearchPath(*searchPath):
			out = append(out, fmt.Sprintf("function %s: search_path %q must list pg_temp last (or be empty)", name, *searchPath))
		}
		if publicExecute {
			out = append(out, fmt.Sprintf("function %s: EXECUTE granted to PUBLIC", name))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: functions: %w", err)
	}
	return out, nil
}

// safeSearchPath reports whether a SECURITY DEFINER search_path keeps
// pg_temp from being searched first: either empty, or pg_temp listed last.
func safeSearchPath(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || v == `""` {
		return true
	}
	parts := strings.Split(v, ",")
	last := strings.Trim(strings.TrimSpace(parts[len(parts)-1]), `"`)
	return last == "pg_temp"
}
