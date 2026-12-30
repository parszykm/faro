package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/parszykm/faro/internal/lamp"
)

type lampCLI struct {
	stdout io.Writer
	stderr io.Writer
}

func defaultLampCLI() lampCLI {
	return lampCLI{
		stdout: os.Stdout,
		stderr: os.Stderr,
	}
}

func runLamp(ctx context.Context, args []string) error {
	return defaultLampCLI().run(ctx, args)
}

func (c lampCLI) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("lamp: missing subcommand (usage: faro lamp create [--count N] [--base-url URL])")
	}
	switch args[0] {
	case "create":
		return c.runCreate(ctx, args[1:])
	default:
		return errors.New("lamp: unknown subcommand (usage: faro lamp create [--count N] [--base-url URL])")
	}
}

func parseLampCreateFlags(args []string) (count int, baseURL string, err error) {
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&count, "count", 1, "number of lamps to register (1-100)")
	fs.StringVar(&baseURL, "base-url", "", "optional base origin for pairing links (defaults to PUBLIC_ORIGIN)")
	if err := fs.Parse(args); err != nil {
		return 0, "", errors.New("lamp create: invalid flags")
	}
	if fs.NArg() > 0 {
		return 0, "", errors.New("lamp create: unexpected positional arguments")
	}
	if count < lamp.MinRegisterCount || count > lamp.MaxRegisterCount {
		return 0, "", fmt.Errorf("lamp create: %w", lamp.ErrInvalidCount)
	}

	if strings.TrimSpace(baseURL) != "" {
		baseURL, err = validateOrigin("--base-url", baseURL)
		if err != nil {
			return 0, "", fmt.Errorf("lamp create: %w", err)
		}
	} else {
		baseURL, err = optionalOriginEnv("PUBLIC_ORIGIN")
		if err != nil {
			return 0, "", fmt.Errorf("lamp create: %w", err)
		}
	}
	return count, baseURL, nil
}

func (c lampCLI) runCreate(ctx context.Context, args []string) error {
	count, baseURL, err := parseLampCreateFlags(args)
	if err != nil {
		return err
	}

	dsn, err := loadMigrateConfig()
	if err != nil {
		return err
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return errors.New("lamp create: connect to database failed")
	}
	defer conn.Close(context.Background())

	registered, err := lamp.Register(ctx, conn, count)
	if err != nil {
		if errors.Is(err, lamp.ErrCodeCollision) {
			return fmt.Errorf("lamp create: %w", lamp.ErrCodeCollision)
		}
		return errors.New("lamp create: database error")
	}

	// Output is written only after Register commits successfully.
	fmt.Fprintf(c.stdout, "registered %d lamp(s) — store each device secret now; it will not be shown again\n", len(registered))
	for i, l := range registered {
		formatted := lamp.FormatPairingCode(l.PairingCode)
		fmt.Fprintf(c.stdout, "\nlamp %d\nid: %s\ncode: %s\n", i+1, l.ID, formatted)
		if baseURL != "" {
			fmt.Fprintf(c.stdout, "link: %s/pair#%s\n", baseURL, formatted)
		}
		fmt.Fprintf(c.stdout, "secret: %s\n", l.DeviceSecret)
	}
	return nil
}
