package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/parszykm/faro/internal/db"
	"github.com/parszykm/faro/internal/dbtest"
)

// TestVerifyRuntimeRole: the server must refuse to run as any role that
// could bypass tenant isolation.
func TestVerifyRuntimeRole(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()

	t.Run("app_user_accepted", func(t *testing.T) {
		if err := env.App.VerifyRuntimeRole(ctx); err != nil {
			t.Fatalf("VerifyRuntimeRole as app_user: %v", err)
		}
	})

	for _, tc := range []struct{ name, dsn string }{
		{"app_migrator_rejected", env.MigratorDSN},
		{"superuser_rejected", env.AdminDSN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := db.Open(ctx, tc.dsn)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			defer d.Close()
			if err := d.VerifyRuntimeRole(ctx); !errors.Is(err, db.ErrUnsafeRole) {
				t.Fatalf("VerifyRuntimeRole error = %v, want ErrUnsafeRole", err)
			}
		})
	}
}
