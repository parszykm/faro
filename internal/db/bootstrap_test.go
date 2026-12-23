package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/parszykm/faro/internal/db"
)

func TestBootstrap_Validation(t *testing.T) {
	validPW := strings.Repeat("a", db.MinBootstrapPasswordLen)
	shortPW := strings.Repeat("a", db.MinBootstrapPasswordLen-1)

	t.Run("empty_dsn", func(t *testing.T) {
		err := db.Bootstrap(context.Background(), db.BootstrapConfig{
			AdminDSN:         "",
			MigratorPassword: validPW,
			AppUserPassword:  validPW,
		})
		if !errors.Is(err, db.ErrInvalidDSN) {
			t.Fatalf("error = %v, want ErrInvalidDSN", err)
		}
	})

	t.Run("short_migrator_password", func(t *testing.T) {
		err := db.Bootstrap(context.Background(), db.BootstrapConfig{
			AdminDSN:         "postgres://admin:pw@127.0.0.1:5432/postgres",
			MigratorPassword: shortPW,
			AppUserPassword:  validPW,
		})
		if err == nil {
			t.Fatal("expected error for short migrator password, got nil")
		}
		if strings.Contains(err.Error(), shortPW) {
			t.Fatalf("error leaked password: %v", err)
		}
	})

	t.Run("short_app_user_password", func(t *testing.T) {
		err := db.Bootstrap(context.Background(), db.BootstrapConfig{
			AdminDSN:         "postgres://admin:pw@127.0.0.1:5432/postgres",
			MigratorPassword: validPW,
			AppUserPassword:  shortPW,
		})
		if err == nil {
			t.Fatal("expected error for short app_user password, got nil")
		}
		if strings.Contains(err.Error(), shortPW) {
			t.Fatalf("error leaked password: %v", err)
		}
	})

	t.Run("nul_byte_in_password", func(t *testing.T) {
		badPW := validPW + "\x00"
		err := db.Bootstrap(context.Background(), db.BootstrapConfig{
			AdminDSN:         "postgres://admin:pw@127.0.0.1:5432/postgres",
			MigratorPassword: badPW,
			AppUserPassword:  validPW,
		})
		if err == nil {
			t.Fatal("expected error for password containing NUL byte, got nil")
		}
		if strings.Contains(err.Error(), validPW) {
			t.Fatalf("error leaked password: %v", err)
		}
	})

	t.Run("malformed_dsn_never_leaks_secret", func(t *testing.T) {
		secret := "SuperSecretAdminPassword987654321"
		malformedDSNs := []string{
			"postgres://admin:" + secret + "@127.0.0.1:notaport/postgres",
			"postgres://admin:" + secret + "@[invalid/postgres",
			"user=admin password=" + secret + " port=notaport",
		}
		for _, dsn := range malformedDSNs {
			err := db.Bootstrap(context.Background(), db.BootstrapConfig{
				AdminDSN:         dsn,
				MigratorPassword: validPW,
				AppUserPassword:  validPW,
			})
			if !errors.Is(err, db.ErrInvalidDSN) {
				t.Fatalf("dsn %q: error = %v, want ErrInvalidDSN", dsn, err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked DSN password: %v", err)
			}
		}
	})
}
