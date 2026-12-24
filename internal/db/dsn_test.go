package db

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParsePoolConfig_PinsMinConnsToZero(t *testing.T) {
	dsn := "postgres://app_user:secret@127.0.0.1:5432/faro?sslmode=disable&pool_min_conns=5&pool_min_idle_conns=3"
	cfg, err := parsePoolConfig(dsn)
	if err != nil {
		t.Fatalf("parsePoolConfig: %v", err)
	}
	if cfg.MinConns != 0 {
		t.Errorf("MinConns = %d, want 0", cfg.MinConns)
	}
	if cfg.MinIdleConns != 0 {
		t.Errorf("MinIdleConns = %d, want 0", cfg.MinIdleConns)
	}
}

func TestMalformedDSN_RedactsPassword(t *testing.T) {
	const secret = "TopSecretPassword1234567890"
	malformed := []string{
		"postgres://app_user:" + secret + "@127.0.0.1:notaport/faro",
		"postgres://app_user:" + secret + "@[broken/faro",
		"user=app_user password=" + secret + " port=notaport",
	}

	for _, dsn := range malformed {
		if _, err := Open(context.Background(), dsn); !errors.Is(err, ErrInvalidDSN) {
			t.Errorf("Open(%q) error = %v, want ErrInvalidDSN", dsn, err)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("Open error leaked password: %v", err)
		}

		if err := Migrate(context.Background(), dsn); !errors.Is(err, ErrInvalidDSN) {
			t.Errorf("Migrate(%q) error = %v, want ErrInvalidDSN", dsn, err)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("Migrate error leaked password: %v", err)
		}

		if err := ValidatePoolDSN(dsn); !errors.Is(err, ErrInvalidDSN) {
			t.Errorf("ValidatePoolDSN(%q) error = %v, want ErrInvalidDSN", dsn, err)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("ValidatePoolDSN error leaked password: %v", err)
		}

		if err := ValidateDSN(dsn); !errors.Is(err, ErrInvalidDSN) {
			t.Errorf("ValidateDSN(%q) error = %v, want ErrInvalidDSN", dsn, err)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("ValidateDSN error leaked password: %v", err)
		}
	}
}
