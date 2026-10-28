// Command dtnd is the disruption-tolerant networking daemon.
//
// Phase 1: it loads (or creates) the node identity, opens the bundle store,
// serves the local API on a Unix socket in the data directory, deletes
// expired bundles periodically, and shuts down cleanly on SIGINT/SIGTERM.
// The UDP socket is bound but idle until discovery and forwarding (Phase 2).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/rumetla/dtnd/internal/api"
	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/node"
	"github.com/rumetla/dtnd/internal/store"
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
	// Defaults are judgement calls sized for a phone: 10,000 bundles of at most
	// ~1 KB each is ~10 MB; the byte cap is the binding limit. See ADR 0005.
	maxBundles := fs.Int("max-bundles", 10000, "maximum stored bundles (0 = unlimited)")
	maxBytes := fs.Int64("max-bytes", 64<<20, "maximum stored bundle bytes (0 = unlimited)")
	expiryEvery := fs.Duration("expiry-interval", 30*time.Second, "how often expired bundles are deleted")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *expiryEvery <= 0 {
		return errors.New("-expiry-interval must be positive")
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

	// 0700: the directory holds the node's private key and the API socket.
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}

	id, created, err := identity.LoadOrCreate(*dataDir)
	if err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(*dataDir, "store.db"), store.Limits{MaxBundles: *maxBundles, MaxBytes: *maxBytes})
	if err != nil {
		return err
	}
	defer st.Close()
	n := node.New(id, st, node.Options{Logger: logger})

	// The API socket goes first: it also guarantees no other dtnd uses this data directory.
	apiListener, err := api.Listen(filepath.Join(*dataDir, api.SocketName))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: api.NewServer(n, logger).Handler(), ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(apiListener) }()

	conn, err := net.ListenPacket("udp", *listen)
	if err != nil {
		srv.Close()
		return fmt.Errorf("listen on %s (choose another port with -listen): %w", *listen, err)
	}
	defer conn.Close()

	if _, err := n.ExpireOnce(ctx); err != nil && ctx.Err() == nil {
		logger.Error("initial expiry sweep failed", "err", err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { n.RunExpiry(ctx, *expiryEvery) })

	logger.Info("dtnd started",
		"version", version.String("dtnd"),
		"node_id", identity.FormatID(id.NodeID()),
		"new_identity", created,
		"listen", conn.LocalAddr().String(),
		"api", apiListener.Addr().String(),
		"data_dir", *dataDir,
	)

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("dtnd stopping", "reason", context.Cause(ctx).Error())
	case err := <-serveErr:
		runErr = fmt.Errorf("api server: %w", err)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	wg.Wait()
	return runErr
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
