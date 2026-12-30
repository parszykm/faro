package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/dbtest"
	"github.com/parszykm/faro/internal/lamp"
	"github.com/parszykm/faro/internal/venue"
)

func TestLampCLI_ValidationAndRedaction(t *testing.T) {
	ctx := context.Background()

	t.Run("missing_and_unknown_subcommand", func(t *testing.T) {
		var out bytes.Buffer
		cli := lampCLI{stdout: &out, stderr: &out}
		if err := cli.run(ctx, nil); err == nil {
			t.Fatal("expected error for missing subcommand")
		}
		if err := cli.run(ctx, []string{"delete"}); err == nil {
			t.Fatal("expected error for unknown subcommand")
		}
	})

	t.Run("invalid_count_bounds", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable")
		for _, raw := range []string{"0", "-1", "101"} {
			var out bytes.Buffer
			cli := lampCLI{stdout: &out, stderr: &out}
			err := cli.run(ctx, []string{"create", "--count", raw})
			if !errors.Is(err, lamp.ErrInvalidCount) {
				t.Errorf("--count %s: err = %v, want ErrInvalidCount", raw, err)
			}
		}
	})

	t.Run("invalid_base_url_and_public_origin", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable")
		for _, bad := range []string{
			"https://faro.example/",
			"https://faro.example/pair",
			"ftp://faro.example",
			"https://user:secret@faro.example",
		} {
			var out bytes.Buffer
			cli := lampCLI{stdout: &out, stderr: &out}
			err := cli.run(ctx, []string{"create", "--base-url", bad})
			if err == nil || !strings.Contains(err.Error(), "--base-url") {
				t.Errorf("--base-url %q: err = %v, want error naming --base-url", bad, err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("--base-url error leaked secret: %v", err)
			}
		}

		t.Setenv("PUBLIC_ORIGIN", "https://faro.example/bad-path")
		var out bytes.Buffer
		cli := lampCLI{stdout: &out, stderr: &out}
		err := cli.run(ctx, []string{"create"})
		if err == nil || !strings.Contains(err.Error(), "PUBLIC_ORIGIN") {
			t.Errorf("bad PUBLIC_ORIGIN: err = %v, want error naming PUBLIC_ORIGIN", err)
		}
	})

	t.Run("missing_migration_env_and_connect_error_redacts_dsn", func(t *testing.T) {
		t.Setenv("PUBLIC_ORIGIN", "")
		t.Setenv("MIGRATION_DATABASE_URL", "")
		var out bytes.Buffer
		cli := lampCLI{stdout: &out, stderr: &out}
		if err := cli.run(ctx, []string{"create"}); err == nil || !strings.Contains(err.Error(), "MIGRATION_DATABASE_URL") {
			t.Fatalf("missing env err = %v, want MIGRATION_DATABASE_URL", err)
		}

		const secret = "SuperSecretMigratorPass999"
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator:"+secret+"@127.0.0.1:1/faro?sslmode=disable")
		err := cli.run(ctx, []string{"create"})
		if err == nil {
			t.Fatal("expected connect failure")
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(out.String(), secret) {
			t.Fatalf("DSN secret leaked: err=%v out=%q", err, out.String())
		}
		if out.Len() != 0 {
			t.Errorf("failed create wrote to stdout: %q", out.String())
		}
	})
}

func TestLampCLI_CreateIntegration(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()
	t.Setenv("MIGRATION_DATABASE_URL", env.MigratorDSN)
	t.Setenv("PUBLIC_ORIGIN", "")

	// 1. --base-url prints formatted codes, links, and one-time secrets.
	var out1, err1 bytes.Buffer
	cli1 := lampCLI{stdout: &out1, stderr: &err1}
	if err := cli1.run(ctx, []string{"create", "--count", "2", "--base-url", "http://localhost:5173"}); err != nil {
		t.Fatalf("lamp create --count 2 --base-url: %v", err)
	}
	text1 := out1.String()
	if !strings.Contains(text1, "will not be shown again") {
		t.Errorf("output missing one-time secret note:\n%s", text1)
	}
	if got := strings.Count(text1, "code: "); got != 2 {
		t.Errorf("code lines = %d, want 2:\n%s", got, text1)
	}
	if got := strings.Count(text1, "link: http://localhost:5173/pair#"); got != 2 {
		t.Errorf("link lines = %d, want 2:\n%s", got, text1)
	}
	if got := strings.Count(text1, "secret: "); got != 2 {
		t.Errorf("secret lines = %d, want 2:\n%s", got, text1)
	}
	if err1.Len() != 0 {
		t.Errorf("unexpected stderr: %q", err1.String())
	}

	// Verify the printed code can be paired by an owner and the secret hashes to a valid 32-byte digest.
	firstCode := extractLineValue(t, text1, "code: ")
	firstSecret := extractLineValue(t, text1, "secret: ")
	if _, ok := lamp.HashDeviceSecret(firstSecret); !ok {
		t.Fatalf("printed secret %q failed HashDeviceSecret", firstSecret)
	}

	migrator, err := pgx.Connect(ctx, env.MigratorDSN)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	defer migrator.Close(context.Background())

	ownerID, err := auth.CreateOwner(ctx, migrator, "cli-lamp-owner@faro.test", "strong-password-123")
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	v, err := venue.NewService(env.App).Create(ctx, ownerID, "Bistro")
	if err != nil {
		t.Fatalf("create venue: %v", err)
	}
	paired, err := lamp.NewService(env.App).Pair(ctx, v.ID, firstCode, "Stolik 1", "")
	if err != nil {
		t.Fatalf("Pair CLI-created lamp: %v", err)
	}
	if lamp.FormatPairingCode(paired.PairingCode) != firstCode {
		t.Errorf("paired formatted code = %q, want %q", lamp.FormatPairingCode(paired.PairingCode), firstCode)
	}

	// 2. Without --base-url or PUBLIC_ORIGIN, no link line is printed.
	var out2 bytes.Buffer
	cli2 := lampCLI{stdout: &out2, stderr: &out2}
	if err := cli2.run(ctx, []string{"create"}); err != nil {
		t.Fatalf("lamp create default: %v", err)
	}
	if strings.Contains(out2.String(), "link:") {
		t.Errorf("expected no link without --base-url/PUBLIC_ORIGIN:\n%s", out2.String())
	}

	// 3. Falls back to PUBLIC_ORIGIN when --base-url is omitted.
	t.Setenv("PUBLIC_ORIGIN", "https://parszykm-faro.fly.dev")
	var out3 bytes.Buffer
	cli3 := lampCLI{stdout: &out3, stderr: &out3}
	if err := cli3.run(ctx, []string{"create"}); err != nil {
		t.Fatalf("lamp create with PUBLIC_ORIGIN: %v", err)
	}
	if !strings.Contains(out3.String(), "link: https://parszykm-faro.fly.dev/pair#") {
		t.Errorf("expected PUBLIC_ORIGIN link:\n%s", out3.String())
	}
}
