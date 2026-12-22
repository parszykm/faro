// Command faro is the Faro server binary.
//
// Usage:
//
//	faro [serve]   run the HTTP server (needs DATABASE_URL; HTTP_ADDR defaults to :8080)
//	faro migrate   apply embedded migrations (needs MIGRATION_DATABASE_URL)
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
	"syscall"
	"time"

	"github.com/parszykm/faro/internal/db"
)

const (
	pingTimeout       = 10 * time.Second
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 15 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, stop, os.Args[1:])
	stop()
	if err != nil {
		slog.Error("faro failed", "err", err)
		os.Exit(1)
	}
}

// run dispatches the subcommand. stop restores default signal handling once
// shutdown has begun, so a second signal terminates immediately.
func run(ctx context.Context, stop context.CancelFunc, args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "serve":
		return runServe(ctx, stop)
	case "migrate":
		return runMigrate(ctx)
	default:
		return fmt.Errorf("unknown command %q (usage: faro [serve|migrate])", cmd)
	}
}

func runServe(ctx context.Context, stop context.CancelFunc) error {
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

	srv := &http.Server{
		Addr:              cfg.httpAddr,
		Handler:           http.NewServeMux(),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		// No WriteTimeout: the bar SSE stream (S-03) is long-lived and
		// would be cut by a global write deadline. Handlers set per-write
		// deadlines instead.
	}

	// Bind before logging, so a busy port fails start-up with a clear error.
	ln, err := net.Listen("tcp", cfg.httpAddr)
	if err != nil {
		return fmt.Errorf("http server: %w", err)
	}
	slog.Info("http server listening", "addr", ln.Addr().String())

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		stop()
	}

	slog.Info("shutting down", "timeout", shutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http server shutdown: %w", err)
	}
	slog.Info("shutdown complete")
	return nil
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
