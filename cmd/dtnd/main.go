// Command dtnd is the disruption-tolerant networking daemon.
//
// Phase 0 skeleton: it parses its configuration, sets up structured logging,
// prepares its data directory, binds its UDP socket and shuts down cleanly on
// SIGINT/SIGTERM. Discovery, storage and forwarding arrive in Phases 1-2.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/rumetla/dtnd/internal/version"
)

// DefaultListen is the default UDP address.
//
// 4556 is IANA-registered for the BPv7 UDP convergence layer (RFC 7122), but
// dtnd's frames are not BPv7, so using 4556 would send unparseable datagrams
// to real DTN nodes. 49556 is in the Dynamic/Private range, which IANA never
// assigns. See docs/adr/0003-udp-convergence-layer.md.
const DefaultListen = ":49556"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "dtnd:", err)
		os.Exit(1)
	}
}

// run is main without the process-global parts, so tests can drive it.
// It returns when ctx is cancelled.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("dtnd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", DefaultListen, "UDP `address` to receive frames on")
	dataDir := fs.String("data-dir", "dtnd-data", "`directory` for the bundle store and node keys")
	logFormat := fs.String("log-format", "json", "log `format`: json or text")
	logLevel := slog.LevelInfo
	fs.TextVar(&logLevel, "log-level", slog.LevelInfo, "log `level`: debug, info, warn or error")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %q", fs.Args())
	}

	if *showVersion {
		_, err := fmt.Fprintln(stdout, version.String("dtnd"))
		return err
	}

	logger, err := newLogger(stderr, *logFormat, logLevel)
	if err != nil {
		return err
	}

	// 0700: the directory will hold the node's private keys (Phase 3).
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}

	conn, err := net.ListenPacket("udp", *listen)
	if err != nil {
		return fmt.Errorf("listen on %s (choose another port with -listen): %w", *listen, err)
	}
	defer conn.Close()

	logger.Info("dtnd started",
		"version", version.String("dtnd"),
		"listen", conn.LocalAddr().String(),
		"data_dir", *dataDir,
	)

	<-ctx.Done()
	logger.Info("dtnd stopping", "reason", context.Cause(ctx).Error())
	return nil
}

func newLogger(w io.Writer, format string, level slog.Level) (*slog.Logger, error) {
	opts := &slog.HandlerOptions{Level: level}
	switch format {
	case "json":
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	case "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("unknown -log-format %q (want json or text)", format)
	}
}
