package main

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/queue"
)

const (
	defaultHTTPAddr = ":8080"

	maxEscalationThreshold = 24 * time.Hour
)

type serveConfig struct {
	databaseURL     string // app_user DSN (subject to forced RLS)
	httpAddr        string
	cookieSecure    bool          // Secure attribute on session cookies (default true)
	trustFlyHeaders bool          // trust Fly-Client-IP for login rate limiting (default false)
	publicOrigin    string        // optional exact allowed Origin for CSRF checks
	escalation      time.Duration // wait after which a call is shown as urgent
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
	escalation, err := optionalSecondsEnv("ESCALATION_THRESHOLD_SECONDS", queue.DefaultEscalationThreshold, maxEscalationThreshold)
	if err != nil {
		return serveConfig{}, err
	}
	return serveConfig{
		databaseURL:     dsn,
		httpAddr:        addr,
		cookieSecure:    cookieSecure,
		trustFlyHeaders: trustFlyHeaders,
		publicOrigin:    publicOrigin,
		escalation:      escalation,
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

// optionalSecondsEnv reads a whole number of seconds between 1 and limit.
func optionalSecondsEnv(name string, defaultVal, limit time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultVal, nil
	}
	maxSecs := int(limit / time.Second)
	secs, err := strconv.Atoi(raw)
	if err != nil || secs < 1 || secs > maxSecs {
		return 0, fmt.Errorf("%s: must be a whole number between 1 and %d", name, maxSecs)
	}
	return time.Duration(secs) * time.Second, nil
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
