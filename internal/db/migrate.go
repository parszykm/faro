package db

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/pressly/goose/v3"

	"github.com/parszykm/faro/migrations"
)

// Migrate applies all pending embedded migrations. migratorDSN must connect
// as app_migrator, which then owns every schema object (including goose's
// goose_db_version table, on which app_user has no grants). Running it again
// with nothing pending is a no-op.
func Migrate(ctx context.Context, migratorDSN string) error {
	if err := ValidateDSN(migratorDSN); err != nil {
		return fmt.Errorf("db: migrate: %w", err)
	}
	sqlDB, err := sql.Open("pgx", migratorDSN)
	if err != nil {
		return fmt.Errorf("db: migrate: open: %w", err)
	}
	defer sqlDB.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS)
	if err != nil {
		return fmt.Errorf("db: migrate: provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("db: migrate: up: %w", err)
	}
	return nil
}
