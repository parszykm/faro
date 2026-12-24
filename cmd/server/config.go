package main

import (
	"fmt"
	"os"

	"github.com/parszykm/faro/internal/db"
)

const defaultHTTPAddr = ":8080"

type serveConfig struct {
	databaseURL string // app_user DSN (subject to forced RLS)
	httpAddr    string
}

func loadServeConfig() (serveConfig, error) {
	dsn, err := requireEnv("DATABASE_URL")
	if err != nil {
		return serveConfig{}, err
	}
	if err := db.ValidatePoolDSN(dsn); err != nil {
		return serveConfig{}, fmt.Errorf("DATABASE_URL: %w", err)
	}
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = defaultHTTPAddr
	}
	return serveConfig{databaseURL: dsn, httpAddr: addr}, nil
}

func loadMigrateConfig() (string, error) {
	dsn, err := requireEnv("MIGRATION_DATABASE_URL")
	if err != nil {
		return "", err
	}
	if err := db.ValidateDSN(dsn); err != nil {
		return "", fmt.Errorf("MIGRATION_DATABASE_URL: %w", err)
	}
	return dsn, nil
}

// requireEnv returns the value of the named environment variable, or an
// error naming it when it is unset or empty.
func requireEnv(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("required environment variable %s is not set", name)
	}
	return v, nil
}
