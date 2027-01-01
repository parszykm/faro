// Command lampsim is a local bench of virtual lamps. It calls Faro exactly as
// a real lamp does, over POST /api/v1/device/call, and is never part of the
// production binary or image.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	defaultAddr   = "127.0.0.1:5179"
	defaultTarget = "http://127.0.0.1:8080"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "lampsim:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	target := os.Getenv("FARO_TARGET")
	if target == "" {
		target = defaultTarget
	}
	fs := flag.NewFlagSet("lampsim", flag.ContinueOnError)
	addr := fs.String("addr", defaultAddr, "address the simulator listens on")
	fs.StringVar(&target, "target", target, "Faro origin to call (default from FARO_TARGET)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("unexpected positional arguments")
	}
	origin, err := parseTarget(target)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok && !tcp.IP.IsLoopback() {
		fmt.Fprintln(os.Stderr, "warning: the simulator is reachable from other devices on this network")
	}
	fmt.Printf("Lamp simulator: http://%s\nCalls are sent to: %s\n", ln.Addr(), origin)

	srv := &http.Server{
		Handler:           newServer(origin),
		ReadHeaderTimeout: 5 * time.Second,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return srv.Close()
	}
	return nil
}
