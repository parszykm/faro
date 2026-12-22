package dbtest

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// CatalogAllowlist lists public tables exempt from the RLS rule. Adding an
// entry is a deliberate, reviewable act: the table must never hold tenant
// data and app_user must have no grants on it.
var CatalogAllowlist = []string{"goose_db_version"}

// Querier is satisfied by *pgx.Conn, *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// CatalogViolations inspects the system catalog of the database q is
// connected to (as a superuser) and returns one human-readable line per
// isolation rule violation. An empty result means the schema is clean.
//
// Rules:
//  1. Every ordinary or partitioned table in schema public has row level
//     security enabled and forced, and at least one policy (except
//     CatalogAllowlist).
//  2. No policy on a public table applies to PUBLIC.
//  3. app_user is not superuser/BYPASSRLS/CREATEROLE, owns no relations,
//     functions or schemas, and is not (even transitively) a member of
//     app_definer or app_migrator.
//  4. app_definer is NOLOGIN and not superuser/BYPASSRLS/CREATEROLE.
//  5. Every SECURITY DEFINER function outside system schemas lives in
//     app_sys, is owned by app_definer, pins search_path, and grants no
//     EXECUTE to PUBLIC.
func CatalogViolations(ctx context.Context, q Querier) ([]string, error) {
	checks := []func(context.Context, Querier) ([]string, error){
		tableRLSViolations,
		publicPolicyViolations,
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
		SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
		       (SELECT count(*) FROM pg_policy p WHERE p.polrelid = c.oid)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relkind IN ('r', 'p')
		  AND c.relname <> ALL ($1)
		ORDER BY c.relname`, CatalogAllowlist)
	if err != nil {
		return nil, fmt.Errorf("catalog: tables: %w", err)
	}
	var out []string
	var (
		name            string
		enabled, forced bool
		policies        int64
	)
	_, err = pgx.ForEachRow(rows, []any{&name, &enabled, &forced, &policies}, func() error {
		if !enabled {
			out = append(out, fmt.Sprintf("table public.%s: row level security is not enabled", name))
		}
		if !forced {
			out = append(out, fmt.Sprintf("table public.%s: row level security is not forced", name))
		}
		if policies == 0 {
			out = append(out, fmt.Sprintf("table public.%s: has no policies", name))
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
		SELECT c.relname, p.polname
		FROM pg_policy p
		JOIN pg_class c ON c.oid = p.polrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND 0 = ANY (p.polroles)
		ORDER BY c.relname, p.polname`)
	if err != nil {
		return nil, fmt.Errorf("catalog: policies: %w", err)
	}
	var out []string
	var table, policy string
	_, err = pgx.ForEachRow(rows, []any{&table, &policy}, func() error {
		out = append(out, fmt.Sprintf("policy %s on table public.%s: applies to PUBLIC (name a role)", policy, table))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("catalog: policies: %w", err)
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
		// The remaining checks call pg_has_role, which errors on unknown roles.
		return []string{"roles missing: " + strings.Join(missing, ", ")}, nil
	}

	rows, err = q.Query(ctx, `
		SELECT
		    u.rolsuper, u.rolbypassrls, u.rolcreaterole,
		    (SELECT count(*) FROM pg_class     WHERE relowner  = u.oid),
		    (SELECT count(*) FROM pg_proc      WHERE proowner  = u.oid),
		    (SELECT count(*) FROM pg_namespace WHERE nspowner  = u.oid),
		    pg_has_role('app_user', 'app_definer', 'MEMBER'),
		    pg_has_role('app_user', 'app_migrator', 'MEMBER'),
		    d.rolcanlogin, d.rolsuper, d.rolbypassrls, d.rolcreaterole
		FROM pg_roles u, pg_roles d
		WHERE u.rolname = 'app_user' AND d.rolname = 'app_definer'`)
	if err != nil {
		return nil, fmt.Errorf("catalog: roles: %w", err)
	}
	var (
		uSuper, uBypass, uCreateRole       bool
		uRels, uFuncs, uSchemas            int64
		uInDefiner, uInMigrator            bool
		dLogin, dSuper, dBypass, dCreateRl bool
	)
	_, err = pgx.CollectExactlyOneRow(rows, func(r pgx.CollectableRow) (struct{}, error) {
		return struct{}{}, r.Scan(&uSuper, &uBypass, &uCreateRole, &uRels, &uFuncs, &uSchemas,
			&uInDefiner, &uInMigrator, &dLogin, &dSuper, &dBypass, &dCreateRl)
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
	add(uInDefiner, "role app_user: is a member of app_definer")
	add(uInMigrator, "role app_user: is a member of app_migrator")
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
		    COALESCE(EXISTS (
		        SELECT 1 FROM unnest(p.proconfig) AS c(setting)
		        WHERE c.setting LIKE 'search_path=%'
		    ), false),
		    has_function_privilege('public', p.oid, 'EXECUTE')
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE p.prosecdef
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("catalog: functions: %w", err)
	}
	var out []string
	var (
		schema, fn, owner     string
		pinned, publicExecute bool
	)
	_, err = pgx.ForEachRow(rows, []any{&schema, &fn, &owner, &pinned, &publicExecute}, func() error {
		name := schema + "." + fn
		if schema != "app_sys" {
			out = append(out, fmt.Sprintf("function %s: SECURITY DEFINER outside schema app_sys", name))
		}
		if owner != "app_definer" {
			out = append(out, fmt.Sprintf("function %s: SECURITY DEFINER owned by %s, not app_definer", name, owner))
		}
		if !pinned {
			out = append(out, fmt.Sprintf("function %s: SECURITY DEFINER without pinned search_path", name))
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
