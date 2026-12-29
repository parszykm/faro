package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/term"

	"github.com/parszykm/faro/internal/auth"
)

type ownerCLI struct {
	stdin        io.Reader
	stdout       io.Writer
	stderr       io.Writer
	isTerminal   func() bool
	readPassword func() ([]byte, error)
}

func defaultOwnerCLI() ownerCLI {
	fd := int(os.Stdin.Fd())
	return ownerCLI{
		stdin:        os.Stdin,
		stdout:       os.Stdout,
		stderr:       os.Stderr,
		isTerminal:   func() bool { return term.IsTerminal(fd) },
		readPassword: func() ([]byte, error) { return term.ReadPassword(fd) },
	}
}

func runOwner(ctx context.Context, args []string) error {
	return defaultOwnerCLI().run(ctx, args)
}

func (c ownerCLI) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("owner: missing subcommand (usage: faro owner [create|reset-password] --email <email> [--generate])")
	}
	switch args[0] {
	case "create":
		return c.runCreate(ctx, args[1:])
	case "reset-password":
		return c.runResetPassword(ctx, args[1:])
	default:
		return errors.New("owner: unknown subcommand (usage: faro owner [create|reset-password] --email <email> [--generate])")
	}
}

func parseOwnerFlags(name string, args []string) (email string, generate bool, err error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&email, "email", "", "owner email address")
	fs.BoolVar(&generate, "generate", false, "generate a random password and print it once")
	if err := fs.Parse(args); err != nil {
		return "", false, fmt.Errorf("owner %s: invalid flags", name)
	}
	if fs.NArg() > 0 {
		return "", false, fmt.Errorf("owner %s: unexpected positional arguments", name)
	}
	if strings.TrimSpace(email) == "" {
		return "", false, fmt.Errorf("owner %s: --email is required", name)
	}
	normalized, err := auth.NormalizeEmail(email)
	if err != nil {
		return "", false, fmt.Errorf("owner %s: %w", name, err)
	}
	return normalized, generate, nil
}

func (c ownerCLI) runCreate(ctx context.Context, args []string) error {
	email, generate, err := parseOwnerFlags("create", args)
	if err != nil {
		return err
	}

	dsn, err := loadMigrateConfig()
	if err != nil {
		return err
	}

	password, err := c.resolvePassword(generate)
	if err != nil {
		return fmt.Errorf("owner create: %w", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return errors.New("owner create: connect to database failed")
	}
	defer conn.Close(context.Background())

	ownerID, err := auth.CreateOwner(ctx, conn, email, password)
	if err != nil {
		if errors.Is(err, auth.ErrOwnerExists) {
			return fmt.Errorf("owner create: %w", auth.ErrOwnerExists)
		}
		if errors.Is(err, auth.ErrWeakPassword) || errors.Is(err, auth.ErrInvalidEmail) {
			return fmt.Errorf("owner create: %w", err)
		}
		return errors.New("owner create: database error")
	}

	fmt.Fprintf(c.stdout, "owner created\nid: %s\nemail: %s\n", ownerID, email)
	if generate {
		fmt.Fprintf(c.stdout, "password: %s\n", password)
	}
	return nil
}

func (c ownerCLI) runResetPassword(ctx context.Context, args []string) error {
	email, generate, err := parseOwnerFlags("reset-password", args)
	if err != nil {
		return err
	}

	dsn, err := loadMigrateConfig()
	if err != nil {
		return err
	}

	password, err := c.resolvePassword(generate)
	if err != nil {
		return fmt.Errorf("owner reset-password: %w", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return errors.New("owner reset-password: connect to database failed")
	}
	defer conn.Close(context.Background())

	err = auth.ResetOwnerPassword(ctx, conn, email, password)
	if err != nil {
		if errors.Is(err, auth.ErrOwnerNotFound) {
			return fmt.Errorf("owner reset-password: %w", auth.ErrOwnerNotFound)
		}
		if errors.Is(err, auth.ErrWeakPassword) || errors.Is(err, auth.ErrInvalidEmail) {
			return fmt.Errorf("owner reset-password: %w", err)
		}
		return errors.New("owner reset-password: database error")
	}

	fmt.Fprintf(c.stdout, "owner password reset (all active sessions revoked)\nemail: %s\n", email)
	if generate {
		fmt.Fprintf(c.stdout, "password: %s\n", password)
	}
	return nil
}

func (c ownerCLI) resolvePassword(generate bool) (string, error) {
	if generate {
		return auth.GeneratePassword()
	}

	if c.isTerminal != nil && c.isTerminal() {
		fmt.Fprint(c.stderr, "Password: ")
		first, err := c.readPassword()
		fmt.Fprintln(c.stderr)
		if err != nil {
			return "", errors.New("failed to read password")
		}
		fmt.Fprint(c.stderr, "Confirm password: ")
		second, err := c.readPassword()
		fmt.Fprintln(c.stderr)
		if err != nil {
			return "", errors.New("failed to read password confirmation")
		}
		if string(first) != string(second) {
			return "", errors.New("passwords do not match")
		}
		plain := string(first)
		if err := auth.ValidatePassword(plain); err != nil {
			return "", err
		}
		return plain, nil
	}

	reader := bufio.NewReader(c.stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("failed to read password from stdin")
	}
	plain := strings.TrimRight(line, "\r\n")
	if err := auth.ValidatePassword(plain); err != nil {
		return "", err
	}
	return plain, nil
}
