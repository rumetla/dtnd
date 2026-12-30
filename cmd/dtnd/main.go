// Command dtnd is the disruption-tolerant networking daemon.
//
// It loads (or creates) the node identity, opens the bundle store, serves
// the local API on a Unix socket in the data directory, deletes expired
// bundles periodically, discovers neighbours by UDP beacons and forwards
// bundles to them (internal/cl), and shuts down cleanly on SIGINT/SIGTERM.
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
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rumetla/dtnd/internal/api"
	"github.com/rumetla/dtnd/internal/cl"
	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/node"
	"github.com/rumetla/dtnd/internal/routing"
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
	routerName := fs.String("router", "epidemic", "forwarding `strategy`: "+strings.Join(routing.Names, ", "))
	copies := fs.Uint("copies", routing.DefaultCopies, "Spray-and-Wait copies L per new bundle (ADR 0009)")
	receipts := fs.Bool("receipts", true, "sign delivery receipts so relays stop carrying delivered bundles (ADR 0011)")
	beaconEvery := fs.Duration("beacon-interval", 3*time.Second, "mean time between discovery beacons (ADR 0004)")
	beaconTo := fs.String("beacon-to", "", "comma-separated `addresses` to send beacons to (default: IPv4 broadcast on the -listen port; \"none\": never beacon, only answer)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *expiryEvery <= 0 {
		return errors.New("-expiry-interval must be positive")
	}
	if *beaconEvery <= 0 {
		return errors.New("-beacon-interval must be positive")
	}
	if *copies > 1<<16 {
		return errors.New("-copies is too large")
	}
	router, err := routing.Parse(*routerName, uint32(*copies)) //nolint:gosec // bounded above
	if err != nil {
		return fmt.Errorf("-router: %w", err)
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
	n := node.New(id, st, node.Options{Logger: logger, InitialCopies: router.InitialCopies(), Receipts: *receipts})

	// The API socket goes first: it also guarantees no other dtnd uses this data directory.
	apiListener, err := api.Listen(filepath.Join(*dataDir, api.SocketName))
	if err != nil {
		return err
	}
	defer apiListener.Close()

	conn, err := listenUDP(ctx, *listen)
	if err != nil {
		return fmt.Errorf("listen on %s (choose another port with -listen): %w", *listen, err)
	}
	targets, err := beaconTargets(*beaconTo, conn.LocalAddr())
	if err != nil {
		conn.Close()
		return fmt.Errorf("-beacon-to: %w", err)
	}
	eng := cl.New(n, conn, cl.Config{BeaconTo: targets, BeaconInterval: *beaconEvery, Router: router, Logger: logger})

	srv := &http.Server{Handler: api.NewServer(n, eng, logger).Handler(), ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(apiListener) }()

	if _, err := n.ExpireOnce(ctx); err != nil && ctx.Err() == nil {
		logger.Error("initial expiry sweep failed", "err", err)
	}
	runCtx, stopAll := context.WithCancel(ctx)
	defer stopAll()
	var wg sync.WaitGroup
	wg.Go(func() { n.RunExpiry(runCtx, *expiryEvery) })
	engErr := make(chan error, 1)
	wg.Go(func() { engErr <- eng.Run(runCtx) }) // closes conn when it returns

	logger.Info("dtnd started",
		"version", version.String("dtnd"),
		"node_id", identity.FormatID(id.NodeID()),
		"new_identity", created,
		"listen", conn.LocalAddr().String(),
		"beacon_to", fmt.Sprint(targets),
		"router", router.Name(),
		"copies", router.InitialCopies(),
		"receipts", *receipts,
		"api", apiListener.Addr().String(),
		"data_dir", *dataDir,
	)

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("dtnd stopping", "reason", context.Cause(ctx).Error())
	case err := <-serveErr:
		runErr = fmt.Errorf("api server: %w", err)
	case err := <-engErr:
		// Run returns nil only once the context is done, and then this case
		// races the one above: a nil here is a normal shutdown, not a failure.
		if err != nil {
			runErr = fmt.Errorf("network: %w", err)
		} else if ctx.Err() == nil {
			runErr = errors.New("network stopped unexpectedly")
		} else {
			logger.Info("dtnd stopping", "reason", context.Cause(ctx).Error())
		}
	}
	stopAll()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	wg.Wait()
	return runErr
}

// listenUDP binds the frame socket with SO_BROADCAST set: Linux refuses to
// send to a broadcast address without it (EACCES, see socket(7)).
func listenUDP(ctx context.Context, addr string) (net.PacketConn, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1) //nolint:gosec // fd fits in int
		})
		if err != nil {
			return err
		}
		return serr
	}}
	return lc.ListenPacket(ctx, "udp", addr)
}

// beaconTargets parses -beacon-to. Empty means the IPv4 limited broadcast
// address on the port the node listens on, which reaches every node on the
// local link without configuration (ADR 0004); "none" disables beacons.
func beaconTargets(flagValue string, local net.Addr) ([]net.Addr, error) {
	switch strings.TrimSpace(flagValue) {
	case "none":
		return nil, nil
	case "":
		port := 0
		if u, ok := local.(*net.UDPAddr); ok {
			port = u.Port
		}
		return []net.Addr{&net.UDPAddr{IP: net.IPv4bcast, Port: port}}, nil
	}
	var out []net.Addr
	for _, s := range strings.Split(flagValue, ",") {
		a, err := net.ResolveUDPAddr("udp", strings.TrimSpace(s))
		if err != nil {
			return nil, err
		}
		if a.Port == 0 {
			return nil, fmt.Errorf("%q has no port", s)
		}
		out = append(out, a)
	}
	return out, nil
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
