// Command faro is the Faro server binary.
//
// Usage:
//
//	faro migrate   apply embedded migrations (needs MIGRATION_DATABASE_URL)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/parszykm/faro/internal/db"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		slog.Error("faro failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: faro migrate")
	}
	switch args[0] {
	case "migrate":
		return runMigrate(ctx)
	default:
		return fmt.Errorf("unknown command %q (usage: faro migrate)", args[0])
	}
}

func runMigrate(ctx context.Context) error {
	dsn, err := requireEnv("MIGRATION_DATABASE_URL")
	if err != nil {
		return err
	}
	if err := db.Migrate(ctx, dsn); err != nil {
		return err
	}
	slog.Info("migrations applied")
	return nil
}
