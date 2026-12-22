package db_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/migrations"
)

// TestMigrate_RoundTrip keeps goose Down sections honest: up -> down to 0
// -> up must leave a clean catalog.
func TestMigrate_RoundTrip(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()

	sqlDB, err := sql.Open("pgx", env.MigratorDSN)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer sqlDB.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS)
	if err != nil {
		t.Fatalf("goose provider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}

	var venues, appSys *string
	if err := env.Admin.QueryRow(ctx,
		"SELECT to_regclass('public.venues')::text, to_regnamespace('app_sys')::text",
	).Scan(&venues, &appSys); err != nil {
		t.Fatalf("inspect after down: %v", err)
	}
	if venues != nil || appSys != nil {
		t.Fatalf("after down to 0: venues=%v app_sys=%v, want both gone", deref(venues), deref(appSys))
	}

	if err := db.Migrate(ctx, env.MigratorDSN); err != nil {
		t.Fatalf("re-apply migrations: %v", err)
	}

	violations, err := dbtest.CatalogViolations(ctx, env.Admin)
	if err != nil {
		t.Fatalf("CatalogViolations: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("catalog violations after round-trip:\n  %s", strings.Join(violations, "\n  "))
	}
}
