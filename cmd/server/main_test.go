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

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/barauth"
	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/device"
	"github.com/parszykm/faro/internal/httpapi"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/queue"
	"github.com/parszykm/faro/internal/realtime"
	"github.com/parszykm/faro/internal/venue"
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

	t.Run("serve_defaults_and_optional_env", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://app_user@127.0.0.1:54329/faro?sslmode=disable")
		t.Setenv("COOKIE_SECURE", "")
		t.Setenv("TRUST_FLY_HEADERS", "")
		t.Setenv("PUBLIC_ORIGIN", "")

		cfg, err := loadServeConfig()
		if err != nil {
			t.Fatalf("loadServeConfig defaults: %v", err)
		}
		if !cfg.cookieSecure || cfg.trustFlyHeaders || cfg.publicOrigin != "" {
			t.Fatalf("unexpected defaults: %+v", cfg)
		}

		t.Setenv("COOKIE_SECURE", "false")
		t.Setenv("TRUST_FLY_HEADERS", "true")
		t.Setenv("PUBLIC_ORIGIN", "https://parszykm-faro.fly.dev")
		cfg, err = loadServeConfig()
		if err != nil {
			t.Fatalf("loadServeConfig explicit: %v", err)
		}
		if cfg.cookieSecure || !cfg.trustFlyHeaders || cfg.publicOrigin != "https://parszykm-faro.fly.dev" {
			t.Fatalf("unexpected explicit cfg: %+v", cfg)
		}
	})

	t.Run("invalid_cookie_secure", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://app_user@127.0.0.1:54329/faro?sslmode=disable")
		t.Setenv("COOKIE_SECURE", "notabool")
		_, err := loadServeConfig()
		if err == nil || !strings.Contains(err.Error(), "COOKIE_SECURE") {
			t.Fatalf("error = %v, want error naming COOKIE_SECURE", err)
		}
	})

	t.Run("invalid_trust_fly_headers", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://app_user@127.0.0.1:54329/faro?sslmode=disable")
		t.Setenv("TRUST_FLY_HEADERS", "nope")
		_, err := loadServeConfig()
		if err == nil || !strings.Contains(err.Error(), "TRUST_FLY_HEADERS") {
			t.Fatalf("error = %v, want error naming TRUST_FLY_HEADERS", err)
		}
	})

	t.Run("escalation_threshold", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://app_user@127.0.0.1:54329/faro?sslmode=disable")
		for raw, want := range map[string]time.Duration{
			"": 5 * time.Minute, "10": 10 * time.Second, "86400": 24 * time.Hour,
			"0": 0, "-5": 0, "86401": 0, "1.5": 0, "5m": 0, "99999999999999999999": 0, // 0: rejected
		} {
			t.Setenv("ESCALATION_THRESHOLD_SECONDS", raw)
			cfg, err := loadServeConfig()
			if want == 0 {
				if err == nil || !strings.Contains(err.Error(), "ESCALATION_THRESHOLD_SECONDS") {
					t.Errorf("%q: error = %v, want error naming the variable", raw, err)
				}
				continue
			}
			if err != nil || cfg.escalation != want {
				t.Errorf("%q: escalation = %v, error = %v, want %v", raw, cfg.escalation, err, want)
			}
		}
	})

	t.Run("invalid_public_origin", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://app_user@127.0.0.1:54329/faro?sslmode=disable")
		for _, bad := range []string{
			"https://parszykm-faro.fly.dev/",
			"https://parszykm-faro.fly.dev/app",
			"ftp://parszykm-faro.fly.dev",
			"parszykm-faro.fly.dev",
			"https://user:pass@parszykm-faro.fly.dev",
		} {
			t.Setenv("PUBLIC_ORIGIN", bad)
			if _, err := loadServeConfig(); err == nil || !strings.Contains(err.Error(), "PUBLIC_ORIGIN") {
				t.Errorf("PUBLIC_ORIGIN=%q: error = %v, want error naming PUBLIC_ORIGIN", bad, err)
			}
		}
	})
}

func TestServeHTTP_ShutdownWithOpenStream(t *testing.T) {
	env := dbtest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A paired bar tablet with a real session.
	migrator, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	defer migrator.Close(context.Background())
	owner, err := auth.CreateOwner(ctx, migrator, "shutdown@faro.test", "strong-password-123")
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	v, err := venue.NewService(env.App).Create(ctx, owner, "Shutdown")
	if err != nil {
		t.Fatalf("create venue: %v", err)
	}
	barAccess := barauth.NewService(env.App)
	code, err := barAccess.CreatePairingCode(ctx, v.ID, "")
	if err != nil {
		t.Fatalf("create pairing code: %v", err)
	}
	sess, err := barAccess.ExchangePairingCode(ctx, code.Code)
	if err != nil {
		t.Fatalf("exchange pairing code: %v", err)
	}

	stopping := make(chan struct{})
	signalStopping := sync.OnceFunc(func() { close(stopping) })
	logger := slog.New(slog.DiscardHandler)
	api := httpapi.NewOwnerAPI(httpapi.OwnerAPIConfig{
		Auth:              auth.NewService(env.App),
		Venues:            venue.NewService(env.App),
		Lamps:             lamp.NewService(env.App),
		Limiter:           auth.NewLoginLimiter(auth.LoginLimiterConfig{}),
		PairingLimiter:    auth.NewAttemptLimiter(auth.AttemptLimiterConfig{}),
		BarAccess:         barAccess,
		Queue:             queue.NewService(env.App),
		Hub:               realtime.NewHub(realtime.HubConfig{}),
		DeviceLimiter:     device.NewLimiter(device.LimiterConfig{}),
		BarPairingLimiter: auth.NewAttemptLimiter(auth.AttemptLimiterConfig{}),
		Stopping:          stopping,
		Logger:            logger,
	})
	handler := httpapi.NewRouter(httpapi.Config{
		Pinger:      env.App,
		Version:     "test-sha",
		Logger:      logger,
		Stopping:    stopping,
		ExtraRoutes: api.Register,
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, cancel, ln, handler, logger, signalStopping)
	}()

	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/bar/stream", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: "faro_bar_session", Value: sess.Token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != "event: queue" {
		t.Fatalf("status %d, first line = %q (err=%v), want %q", resp.StatusCode, scanner.Text(), scanner.Err(), "event: queue")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveHTTP shutdown error = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("serveHTTP did not shut down within 1s with an open stream")
	}
}
