// Command dbsetup prepares a managed PostgreSQL server for Faro: it creates or
// re-asserts the three isolation roles, sets passwords for app_migrator and
// app_user in the same transaction, and ensures the "faro" database exists and
// is owned by app_migrator.
//
// It is intentionally separate from cmd/server so no provider-admin code ships
// in the runtime image.
//
// Required environment variables:
//
//	BOOTSTRAP_DATABASE_URL  direct provider-admin DSN (e.g. Neon default role)
//	APP_MIGRATOR_PASSWORD   password for app_migrator (>= 32 characters)
//	APP_USER_PASSWORD       password for app_user (>= 32 characters)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/parszykm/faro/internal/db"
)

const bootstrapTimeout = 60 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error("dbsetup failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	adminDSN, err := requireEnv("BOOTSTRAP_DATABASE_URL")
	if err != nil {
		return err
	}
	migratorPW, err := requireEnv("APP_MIGRATOR_PASSWORD")
	if err != nil {
		return err
	}
	appUserPW, err := requireEnv("APP_USER_PASSWORD")
	if err != nil {
		return err
	}

	runCtx, cancel := context.WithTimeout(ctx, bootstrapTimeout)
	defer cancel()

	if err := db.Bootstrap(runCtx, db.BootstrapConfig{
		AdminDSN:         adminDSN,
		MigratorPassword: migratorPW,
		AppUserPassword:  appUserPW,
		DatabaseName:     db.DefaultDatabaseName,
	}); err != nil {
		return err
	}

	slog.Info("managed database bootstrap complete", "database", db.DefaultDatabaseName)
	return nil
}

func requireEnv(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("required environment variable %s is not set", name)
	}
	return v, nil
}
