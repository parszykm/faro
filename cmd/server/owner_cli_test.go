package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/parszykm/faro/internal/auth"
	"github.com/parszykm/faro/internal/dbtest"
)

func TestOwnerCLI_ValidationAndTTYMismatch(t *testing.T) {
	ctx := context.Background()

	t.Run("missing_subcommand", func(t *testing.T) {
		var out bytes.Buffer
		cli := ownerCLI{stdin: strings.NewReader(""), stdout: &out, stderr: &out}
		if err := cli.run(ctx, nil); err == nil {
			t.Fatal("expected error for missing subcommand")
		}
	})

	t.Run("missing_email", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable")
		var out bytes.Buffer
		cli := ownerCLI{stdin: strings.NewReader(""), stdout: &out, stderr: &out}
		if err := cli.run(ctx, []string{"create", "--generate"}); err == nil || !strings.Contains(err.Error(), "--email") {
			t.Fatalf("error = %v, want --email required", err)
		}
	})

	t.Run("missing_migration_env", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "")
		var out bytes.Buffer
		cli := ownerCLI{stdin: strings.NewReader("strong-password-123\n"), stdout: &out, stderr: &out}
		err := cli.run(ctx, []string{"create", "--email", "owner@faro.test"})
		if err == nil || !strings.Contains(err.Error(), "MIGRATION_DATABASE_URL") {
			t.Fatalf("error = %v, want MIGRATION_DATABASE_URL missing", err)
		}
	})

	t.Run("tty_password_mismatch_does_not_echo_secret", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable")
		var out, errBuf bytes.Buffer
		prompts := [][]byte{[]byte("first-secret-password"), []byte("second-secret-password")}
		idx := 0
		cli := ownerCLI{
			stdin:      strings.NewReader(""),
			stdout:     &out,
			stderr:     &errBuf,
			isTerminal: func() bool { return true },
			readPassword: func() ([]byte, error) {
				b := prompts[idx]
				idx++
				return b, nil
			},
		}
		err := cli.run(ctx, []string{"create", "--email", "owner@faro.test"})
		if err == nil || !strings.Contains(err.Error(), "do not match") {
			t.Fatalf("error = %v, want passwords do not match", err)
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(out.String(), "secret") || strings.Contains(errBuf.String(), "secret") {
			t.Fatal("secret leaked in error or output")
		}
	})

	t.Run("weak_password_piped", func(t *testing.T) {
		t.Setenv("MIGRATION_DATABASE_URL", "postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable")
		var out bytes.Buffer
		cli := ownerCLI{stdin: strings.NewReader("short\n"), stdout: &out, stderr: &out}
		err := cli.run(ctx, []string{"create", "--email", "owner@faro.test"})
		if !errors.Is(err, auth.ErrWeakPassword) {
			t.Fatalf("error = %v, want ErrWeakPassword", err)
		}
		if strings.Contains(err.Error(), "short") || strings.Contains(err.Error(), "owner@faro.test") {
			t.Fatalf("sensitive input leaked in error: %v", err)
		}
	})
}

func TestOwnerCLI_CreateAndResetIntegration(t *testing.T) {
	env := dbtest.New(t)
	ctx := context.Background()
	t.Setenv("MIGRATION_DATABASE_URL", env.MigratorDSN)

	svc := auth.NewService(env.App)

	// 1. Piped stdin password creates owner who can log in.
	var out1, err1 bytes.Buffer
	const pipedPassword = "piped-strong-password-987"
	cli1 := ownerCLI{
		stdin:      strings.NewReader(pipedPassword + "\n"),
		stdout:     &out1,
		stderr:     &err1,
		isTerminal: func() bool { return false },
	}
	if err := cli1.run(ctx, []string{"create", "--email", "Piped@Faro.Test"}); err != nil {
		t.Fatalf("cli create (piped): %v", err)
	}
	if strings.Contains(out1.String(), pipedPassword) {
		t.Fatal("user-supplied password must never be printed to stdout")
	}
	tok, _, err := svc.Login(ctx, "piped@faro.test", pipedPassword)
	if err != nil {
		t.Fatalf("Login after piped create: %v", err)
	}

	// Duplicate create fails with ErrOwnerExists and does not echo email.
	var dupOut bytes.Buffer
	cliDup := ownerCLI{stdin: strings.NewReader(""), stdout: &dupOut, stderr: &dupOut}
	err = cliDup.run(ctx, []string{"create", "--email", "piped@faro.test", "--generate"})
	if !errors.Is(err, auth.ErrOwnerExists) {
		t.Fatalf("duplicate create error = %v, want ErrOwnerExists", err)
	}
	if strings.Contains(err.Error(), "piped@faro.test") {
		t.Fatalf("email leaked in duplicate error: %v", err)
	}
	if strings.Contains(dupOut.String(), "password") {
		t.Fatalf("failed create printed a password: %q", dupOut.String())
	}

	// 2. --generate creates owner and prints one password that verifies.
	var out2, err2 bytes.Buffer
	cli2 := ownerCLI{stdin: strings.NewReader(""), stdout: &out2, stderr: &err2}
	if err := cli2.run(ctx, []string{"create", "--email", "gen@faro.test", "--generate"}); err != nil {
		t.Fatalf("cli create (--generate): %v", err)
	}
	if n := strings.Count(out2.String()+err2.String(), "password: "); n != 1 {
		t.Fatalf("generated password printed %d times, want exactly 1", n)
	}
	genPassword := extractLineValue(t, out2.String(), "password: ")
	if n := strings.Count(out2.String()+err2.String(), genPassword); n != 1 {
		t.Fatalf("generated password value appears %d times, want exactly 1", n)
	}
	if _, _, err := svc.Login(ctx, "gen@faro.test", genPassword); err != nil {
		t.Fatalf("Login with generated password: %v", err)
	}

	// 3. reset-password for unknown email fails with ErrOwnerNotFound.
	var outUnknown bytes.Buffer
	cliUnknown := ownerCLI{stdin: strings.NewReader(""), stdout: &outUnknown, stderr: &outUnknown}
	if err := cliUnknown.run(ctx, []string{"reset-password", "--email", "nobody@faro.test", "--generate"}); !errors.Is(err, auth.ErrOwnerNotFound) {
		t.Fatalf("reset-password unknown error = %v, want ErrOwnerNotFound", err)
	}
	if strings.Contains(outUnknown.String(), "password") {
		t.Fatalf("failed reset printed a password: %q", outUnknown.String())
	}

	// 4. reset-password --generate revokes existing sessions and updates password.
	var outReset, errReset bytes.Buffer
	cliReset := ownerCLI{stdin: strings.NewReader(""), stdout: &outReset, stderr: &errReset}
	if err := cliReset.run(ctx, []string{"reset-password", "--email", "piped@faro.test", "--generate"}); err != nil {
		t.Fatalf("cli reset-password: %v", err)
	}
	newPassword := extractLineValue(t, outReset.String(), "password: ")
	if _, err := svc.Authenticate(ctx, tok); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("old session still valid after CLI reset-password: err = %v", err)
	}
	if _, _, err := svc.Login(ctx, "piped@faro.test", newPassword); err != nil {
		t.Fatalf("Login with reset generated password: %v", err)
	}
}

func extractLineValue(t *testing.T, text, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("prefix %q not found in output:\n%s", prefix, text)
	return ""
}
