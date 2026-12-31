// Command faro is the Faro server binary.
//
// Usage:
//
//	faro [serve]   run the HTTP server (needs DATABASE_URL; HTTP_ADDR defaults to :8080)
//	               ESCALATION_THRESHOLD_SECONDS overrides the 300 s urgent threshold
//	faro migrate   apply embedded migrations (needs MIGRATION_DATABASE_URL)
//	faro owner     operator owner management (needs MIGRATION_DATABASE_URL)
//	faro lamp      operator lamp registration (needs MIGRATION_DATABASE_URL)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/device"
	"github.com/parszykm/faro/internal/httpapi"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/queue"
	"github.com/parszykm/faro/internal/realtime"
	"github.com/parszykm/faro/internal/venue"
	"github.com/parszykm/faro/internal/webui"
)

// version is stamped at build time via -ldflags "-X main.version=<sha>".
var version = "dev"

const (
	pingTimeout       = 10 * time.Second
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 15 * time.Second
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("version", version)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, stop, os.Args[1:], logger)
	stop()
	if err != nil {
		logger.Error("faro failed", "err", err)
		os.Exit(1)
	}
}

// run dispatches the subcommand. stop restores default signal handling once
// shutdown has begun, so a second signal terminates immediately.
func run(ctx context.Context, stop context.CancelFunc, args []string, logger *slog.Logger) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "serve":
		return runServe(ctx, stop, logger)
	case "migrate":
		return runMigrate(ctx, logger)
	case "owner":
		return runOwner(ctx, args[1:])
	case "lamp":
		return runLamp(ctx, args[1:])
	default:
		return fmt.Errorf("unknown command %q (usage: faro [serve|migrate|owner|lamp])", cmd)
	}
}

func runServe(ctx context.Context, stop context.CancelFunc, logger *slog.Logger) error {
	cfg, err := loadServeConfig()
	if err != nil {
		return err
	}

	database, err := db.Open(ctx, cfg.databaseURL)
	if err != nil {
		return err
	}
	defer database.Close() // after the server has stopped

	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	err = database.Ping(pingCtx)
	if err == nil {
		err = database.VerifyRuntimeRole(pingCtx)
	}
	cancel()
	if err != nil {
		return err
	}

	stopping := make(chan struct{})
	var stopOnce sync.Once
	signalStopping := func() {
		stopOnce.Do(func() { close(stopping) })
	}

	spaFS, err := webui.DistFS()
	if err != nil {
		return fmt.Errorf("load embedded web assets: %w", err)
	}

	authSvc := auth.NewService(database)
	venueSvc := venue.NewService(database)
	lampSvc := lamp.NewService(database)
	loginLimiter := auth.NewLoginLimiter(auth.LoginLimiterConfig{})
	pairingLimiter := auth.NewAttemptLimiter(auth.AttemptLimiterConfig{})
	ownerAPI := httpapi.NewOwnerAPI(httpapi.OwnerAPIConfig{
		Auth:              authSvc,
		Venues:            venueSvc,
		Lamps:             lampSvc,
		Limiter:           loginLimiter,
		PairingLimiter:    pairingLimiter,
		BarAccess:         barauth.NewService(database),
		Queue:             queue.NewService(database, queue.WithEscalationThreshold(cfg.escalation)),
		Hub:               realtime.NewHub(realtime.HubConfig{}),
		DeviceLimiter:     device.NewLimiter(device.LimiterConfig{}),
		BarPairingLimiter: auth.NewAttemptLimiter(auth.AttemptLimiterConfig{}),
		Stopping:          stopping,
		Logger:            logger,
		CookieSecure:      cfg.cookieSecure,
		TrustFlyHeaders:   cfg.trustFlyHeaders,
		PublicOrigin:      cfg.publicOrigin,
		SPA:               spaFS,
	})

	routerCfg := httpapi.Config{
		Pinger:      database,
		Version:     version,
		Logger:      logger,
		Stopping:    stopping,
		ExtraRoutes: ownerAPI.Register,
	}
	handler := httpapi.NewRouter(routerCfg)

	// Bind before logging, so a busy port fails start-up with a clear error.
	ln, err := net.Listen("tcp", cfg.httpAddr)
	if err != nil {
		return fmt.Errorf("http server: %w", err)
	}

	return serveHTTP(ctx, stop, ln, handler, logger, signalStopping)
}

func serveHTTP(
	ctx context.Context,
	stop context.CancelFunc,
	ln net.Listener,
	handler http.Handler,
	logger *slog.Logger,
	onShutdown func(),
) error {
	srv := &http.Server{
		Handler:           handler,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		// No WriteTimeout: long-lived SSE streams would be cut by a global
		// write deadline. Handlers set per-write deadlines instead.
	}
	if onShutdown != nil {
		srv.RegisterOnShutdown(onShutdown)
	}

	logger.Info("http server listening", "addr", ln.Addr().String())

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		if stop != nil {
			stop()
		}
	}

	logger.Info("shutting down", "timeout", shutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http server shutdown: %w", err)
	}
	logger.Info("shutdown complete")
	return nil
}

func runMigrate(ctx context.Context, logger *slog.Logger) error {
	dsn, err := loadMigrateConfig()
	if err != nil {
		return err
	}
	if err := db.Migrate(ctx, dsn); err != nil {
		return err
	}
	logger.Info("migrations applied")
	return nil
}
