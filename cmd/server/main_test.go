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

type noopPinger struct{}

func (noopPinger) Ping(context.Context) error { return nil }

func TestServeHTTP_ShutdownWithOpenStream(t *testing.T) {
	stopping := make(chan struct{})
	var stopOnce sync.Once
	signalStopping := func() { stopOnce.Do(func() { close(stopping) }) }

	streamOpen := make(chan struct{})
	logger := slog.New(slog.DiscardHandler)
	handler := httpapi.NewRouter(httpapi.Config{
		Pinger:   noopPinger{},
		Version:  "test-sha",
		Logger:   logger,
		Stopping: stopping,
		ExtraRoutes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /stream", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("event: state\ndata: ok\n\n"))
				_ = http.NewResponseController(w).Flush()
				close(streamOpen)
				select {
				case <-stopping:
				case <-r.Context().Done():
				}
			})
		},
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

	resp, err := http.Get("http://" + ln.Addr().String() + "/stream")
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != "event: state" {
		t.Fatalf("first line = %q (err=%v), want %q", scanner.Text(), scanner.Err(), "event: state")
	}
	<-streamOpen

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
