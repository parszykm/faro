package main

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/httpapi"
	"github.com/parszykm/faro/internal/sseprobe"
)

func TestLoadConfig_ValidationAndRedaction(t *testing.T) {
	const secret = "VerySecretConfigPassword999"

	t.Run("missing_database_url", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "")
		_, err := loadServeConfig()
		if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Fatalf("error = %v, want error naming DATABASE_URL", err)
		}
	})

	t.Run("malformed_database_url_redacts_password", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://app_user:"+secret+"@127.0.0.1:notaport/faro")
		_, err := loadServeConfig()
		if !errors.Is(err, db.ErrInvalidDSN) {
			t.Fatalf("error = %v, want ErrInvalidDSN", err)
		}
		if !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Errorf("error = %v, want variable name DATABASE_URL", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked password: %v", err)
		}
	})

	t.Run("missing_migration_database_url", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "")
		_, err := loadMigrateConfig()
		if err == nil || !strings.Contains(err.Error(), "MIGRATION_DATABASE_URL") {
			t.Fatalf("error = %v, want error naming MIGRATION_DATABASE_URL", err)
		}
	})

	t.Run("malformed_migration_database_url_redacts_password", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator:"+secret+"@127.0.0.1:notaport/faro")
		_, err := loadMigrateConfig()
		if !errors.Is(err, db.ErrInvalidDSN) {
			t.Fatalf("error = %v, want ErrInvalidDSN", err)
		}
		if !strings.Contains(err.Error(), "MIGRATION_DATABASE_URL") {
			t.Errorf("error = %v, want variable name MIGRATION_DATABASE_URL", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked password: %v", err)
		}
	})
}

func TestServe_RefusesShortProbeToken(t *testing.T) {
	const short = "short-probe-token"
	t.Setenv("DATABASE_URL", "postgres://app_user@127.0.0.1:1/faro?sslmode=disable")
	t.Setenv("SSE_PROBE_TOKEN", short)
	err := run(context.Background(), func() {}, []string{"serve"}, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "SSE_PROBE_TOKEN") {
		t.Fatalf("error = %v, want error naming SSE_PROBE_TOKEN", err)
	}
	if strings.Contains(err.Error(), short) {
		t.Fatalf("error leaked token: %v", err)
	}
}

type noopPinger struct{}

func (noopPinger) Ping(context.Context) error { return nil }

func TestServeHTTP_ShutdownWithOpenStream(t *testing.T) {
	stopping := make(chan struct{})
	var stopOnce sync.Once
	signalStopping := func() { stopOnce.Do(func() { close(stopping) }) }

	const token = "shutdown-test-token-0123456789-0123456789"
	probe, err := sseprobe.New(token, "test-sha", stopping)
	if err != nil {
		t.Fatalf("sseprobe.New: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	handler := httpapi.NewRouter(httpapi.Config{
		Pinger:      noopPinger{},
		Version:     "test-sha",
		Logger:      logger,
		Stopping:    stopping,
		ExtraRoutes: probe.Register,
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, cancel, ln, handler, logger, signalStopping)
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/_probe/" + token + "/stream")
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != "event: state" {
		t.Fatalf("first line = %q (err=%v), want %q", scanner.Text(), scanner.Err(), "event: state")
	}

	start := time.Now()
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveHTTP shutdown error = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("serveHTTP did not shut down within 1s with an open stream")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("shutdown took %v, want <= 1s", elapsed)
	}
}
