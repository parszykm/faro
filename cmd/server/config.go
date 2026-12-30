package main

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/sseprobe"
)

const defaultHTTPAddr = ":8080"

type serveConfig struct {
	databaseURL     string // app_user DSN (subject to forced RLS)
	httpAddr        string
	probeToken      string // enables the temporary SSE probe; removed in S-03
	cookieSecure    bool   // Secure attribute on session cookies (default true)
	trustFlyHeaders bool   // trust Fly-Client-IP for login rate limiting (default false)
	publicOrigin    string // optional exact allowed Origin for CSRF checks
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
	probeToken := os.Getenv("SSE_PROBE_TOKEN")
	if probeToken != "" {
		if err := sseprobe.ValidateToken(probeToken); err != nil {
			return serveConfig{}, fmt.Errorf("SSE_PROBE_TOKEN: %w", err)
		}
	}
	cookieSecure, err := optionalBoolEnv("COOKIE_SECURE", true)
	if err != nil {
		return serveConfig{}, err
	}
	trustFlyHeaders, err := optionalBoolEnv("TRUST_FLY_HEADERS", false)
	if err != nil {
		return serveConfig{}, err
	}
	publicOrigin, err := optionalOriginEnv("PUBLIC_ORIGIN")
	if err != nil {
		return serveConfig{}, err
	}
	return serveConfig{
		databaseURL:     dsn,
		httpAddr:        addr,
		probeToken:      probeToken,
		cookieSecure:    cookieSecure,
		trustFlyHeaders: trustFlyHeaders,
		publicOrigin:    publicOrigin,
	}, nil
}

func optionalBoolEnv(name string, defaultVal bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultVal, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: invalid boolean value", name)
	}
	return v, nil
}

func optionalOriginEnv(name string) (string, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return "", nil
	}
	return validateOrigin(name, raw)
}

func validateOrigin(label, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		u.Host == "" ||
		u.User != nil ||
		u.Path != "" ||
		u.RawQuery != "" ||
		u.Fragment != "" {
		return "", fmt.Errorf("%s: must be a bare origin in the form scheme://host[:port]", label)
	}
	return u.Scheme + "://" + u.Host, nil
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
