// Package httpapi wires Faro's HTTP routes, health checks, request logging,
// and panic recovery.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
)

// Pinger verifies database connectivity for /readyz.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Config carries the explicit dependencies for the HTTP router.
type Config struct {
	Pinger   Pinger
	Version  string
	Logger   *slog.Logger
	Stopping <-chan struct{}

	// ExtraRoutes, if non-nil, registers additional routes on the ServeMux
	// before middleware wraps it.
	ExtraRoutes func(mux *http.ServeMux)
}

// NewRouter builds the HTTP handler with health endpoints, panic recovery,
// and safe structured request logging.
func NewRouter(cfg Config) http.Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	version := cfg.Version
	if version == "" {
		version = "dev"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz(version))
	mux.Handle("GET /readyz", newReadyChecker(cfg.Pinger, logger, cfg.Stopping))
	if cfg.ExtraRoutes != nil {
		cfg.ExtraRoutes(mux)
	}

	return loggingAndRecovery(logger, mux)
}
