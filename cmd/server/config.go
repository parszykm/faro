package main

import (
	"fmt"
	"os"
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
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = defaultHTTPAddr
	}
	return serveConfig{databaseURL: dsn, httpAddr: addr}, nil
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
