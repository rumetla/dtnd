package cl

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/netsim"
	"github.com/rumetla/dtnd/internal/node"
	"github.com/rumetla/dtnd/internal/routing"
	"github.com/rumetla/dtnd/internal/store"
	"github.com/rumetla/dtnd/internal/wire"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

const port = 49556

var bcast = &net.UDPAddr{IP: net.IPv4bcast, Port: port}

// Timings 60x faster than the defaults, so a test contact lasts milliseconds.
func fastConfig(r routing.Router) Config {
	return Config{
		BeaconTo: []net.Addr{bcast}, BeaconInterval: 50 * time.Millisecond, Router: r,
		InitialRTO: 50 * time.Millisecond, MinRTO: 10 * time.Millisecond, MaxRTO: 200 * time.Millisecond,
	}
}

type testNode struct {
	*node.Node
	eng  *Engine
	host string
}

func logger(t *testing.T) *slog.Logger {
	if os.Getenv("CL_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})).With("test", t.Name())
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// start runs a node with a fresh identity and store on the network at host.
func start(t *testing.T, nw *netsim.Network, host string, cfg Config) *testNode {
	t.Helper()
	id, err := identity.Generate(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "store.db"), store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	log := logger(t).With("node", host)
	n := node.New(id, st, node.Options{Logger: log})
	conn, err := nw.Listen(fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Logger = log
	eng := New(n, conn, cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- eng.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("%s: Run: %v", host, err)
		}
		st.Close()
	})
	return &testNode{Node: n, eng: eng, host: host}
}

func send(t *testing.T, from, to *testNode, text string, prio dtnpb.Priority) []byte {
	t.Helper()
	res, err := from.Send(context.Background(), to.Identity().Contact(), []byte(text), prio, time.Hour)
	if err != nil || res.Outcome != node.Stored {
		t.Fatalf("send: %+v %v", res, err)
	}
	return res.ID
}

func inbox(t *testing.T, n *testNode) []store.Message {
	t.Helper()
	m, err := n.Store().Inbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func stored(t *testing.T, n *testNode, id []byte) bool {
	t.Helper()
	ok, err := n.Store().Has(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// eventually polls cond until it holds or the deadline passes.
func eventually(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("not within %v: %s", within, what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDeliversToNeighbour(t *testing.T) {
	for _, r := range []routing.Router{routing.Direct{}, routing.Epidemic{}} {
		t.Run(r.Name(), func(t *testing.T) {
			nw := netsim.New(1)
			a := start(t, nw, "10.0.0.1", fastConfig(r))
			b := start(t, nw, "10.0.0.2", fastConfig(r))
			id := send(t, a, b, "hello b", dtnpb.Priority_PRIORITY_NORMAL)

			eventually(t, 5*time.Second, "b receives", func() bool { return len(inbox(t, b)) == 1 })
			if got := string(inbox(t, b)[0].Payload); got != "hello b" {
				t.Fatalf("payload %q", got)
			}
			// The destination has it, so no router keeps carrying it.
			eventually(t, time.Second, "a drops its copy", func() bool { return !stored(t, a, id) })
			// Delivery can beat mutual discovery: b answers a's Summary before
			// a's own beacon reaches it, since a's first beacon may predate b's
			// socket. Discovery must still complete within a few intervals.
			eventually(t, time.Second, "both list each other", func() bool {
				return len(a.eng.Neighbours()) == 1 && len(b.eng.Neighbours()) == 1
			})
		})
	}
}

// line builds a—b—c where a and c can never hear each other.
func line(t *testing.T, r routing.Router) (nw *netsim.Network, a, b, c *testNode) {
	nw = netsim.New(2)
	nw.Cut("10.0.0.1", "10.0.0.3")
	a = start(t, nw, "10.0.0.1", fastConfig(r))
	b = start(t, nw, "10.0.0.2", fastConfig(r))
	c = start(t, nw, "10.0.0.3", fastConfig(r))
	return
}

func TestEpidemicRelaysAcrossAHop(t *testing.T) {
	_, a, b, c := line(t, routing.Epidemic{})
	id := send(t, a, c, "via b", dtnpb.Priority_PRIORITY_HIGH)

	eventually(t, 5*time.Second, "c receives via b", func() bool { return len(inbox(t, c)) == 1 })
	if got := string(inbox(t, c)[0].Payload); got != "via b" {
		t.Fatalf("payload %q", got)
	}
	if len(inbox(t, b)) != 0 {
		t.Fatal("the relay could read the bundle")
	}
	// b handed it to the destination and dropped it; a only gave it to a
	// relay, so epidemic keeps a's copy (receipts are Phase 3).
	eventually(t, time.Second, "b drops its copy", func() bool { return !stored(t, b, id) })
	if !stored(t, a, id) {
		t.Fatal("a dropped its copy after handing it to a relay")
	}
	// b must not pull the bundle back from a now that it delivered it
	// onwards: Known covers more than the store.
	time.Sleep(300 * time.Millisecond)
	if stored(t, b, id) || len(inbox(t, c)) != 1 {
		t.Fatal("bundle travelled again after delivery")
	}
}

func TestDirectWaitsForTheDestination(t *testing.T) {
	nw, a, b, c := line(t, routing.Direct{})
	id := send(t, a, c, "only for c", dtnpb.Priority_PRIORITY_NORMAL)

	eventually(t, 5*time.Second, "everyone in contact with b", func() bool { return len(b.eng.Neighbours()) == 2 })
	time.Sleep(500 * time.Millisecond) // ten beacon intervals
	if len(inbox(t, c)) != 0 || stored(t, b, id) {
		t.Fatal("direct delivery used a relay")
	}

	nw.Heal("10.0.0.1", "10.0.0.3")
	eventually(t, 5*time.Second, "c receives once it meets a", func() bool { return len(inbox(t, c)) == 1 })
}

func TestManyBundlesOverALossyLink(t *testing.T) {
	nw := netsim.New(3)
	nw.SetLoss(0.3) // each way, so a bundle and its ack both get through 49% of the time
	a := start(t, nw, "10.0.0.1", fastConfig(routing.Epidemic{}))
	b := start(t, nw, "10.0.0.2", fastConfig(routing.Epidemic{}))
	const total = 125 // three Summary pages
	for i := range total {
		send(t, a, b, fmt.Sprintf("msg %d", i), dtnpb.Priority_PRIORITY_NORMAL)
	}
	eventually(t, 60*time.Second, "all bundles arrive", func() bool { return len(inbox(t, b)) == total })
	st := a.eng.Stats()
	// Not BundlesAcked == total: a bundle whose acks were all lost is given
	// up, then left out of the next Request because b has it.
	if st.Retransmissions == 0 || st.BundlesSent < total {
		t.Fatalf("stats under 30%% loss: %+v", st)
	}
	t.Logf("a: %+v; network: %+v", st, nw.Stats())
}

func TestHigherPriorityGoesFirst(t *testing.T) {
	nw := netsim.New(4)
	nw.Cut("10.0.0.1", "10.0.0.2")
	a := start(t, nw, "10.0.0.1", fastConfig(routing.Epidemic{}))
	b := start(t, nw, "10.0.0.2", fastConfig(routing.Epidemic{}))
	for i := range 5 {
		send(t, a, b, fmt.Sprintf("normal %d", i), dtnpb.Priority_PRIORITY_NORMAL)
	}
	sos := send(t, a, b, "sos", dtnpb.Priority_PRIORITY_SOS) // newest, yet first
	nw.Heal("10.0.0.1", "10.0.0.2")

	eventually(t, 10*time.Second, "all arrive", func() bool { return len(inbox(t, b)) == 6 })
	var first store.Message
	for _, m := range inbox(t, b) {
		if first.ID == nil || m.Received.Before(first.Received) {
			first = m
		}
	}
	if string(first.ID) != string(sos) {
		// Ties at millisecond resolution are possible; the SOS must still be among the first.
		for _, m := range inbox(t, b) {
			if string(m.ID) == string(sos) && m.Received.After(first.Received) {
				t.Fatalf("SOS arrived at %v, a normal bundle at %v", m.Received, first.Received)
			}
		}
	}
}

func TestNeighbourLostAndFoundAgain(t *testing.T) {
	nw := netsim.New(5)
	a := start(t, nw, "10.0.0.1", fastConfig(routing.Epidemic{}))
	b := start(t, nw, "10.0.0.2", fastConfig(routing.Epidemic{}))
	eventually(t, 5*time.Second, "contact", func() bool { return len(a.eng.Neighbours()) == 1 })

	nw.Cut("10.0.0.1", "10.0.0.2")
	eventually(t, 2*time.Second, "contact lost", func() bool { return len(a.eng.Neighbours()) == 0 })
	send(t, a, b, "while apart", dtnpb.Priority_PRIORITY_NORMAL) // carried, not lost

	nw.Heal("10.0.0.1", "10.0.0.2")
	eventually(t, 5*time.Second, "delivered after the link returns", func() bool { return len(inbox(t, b)) == 1 })
}

func TestIgnoresForgedBeacons(t *testing.T) {
	nw := netsim.New(6)
	a := start(t, nw, "10.0.0.1", fastConfig(routing.Epidemic{}))
	evil, err := nw.Listen("10.0.0.66:49556")
	if err != nil {
		t.Fatal(err)
	}
	defer evil.Close()
	other, _ := identity.Generate(nil)
	c := other.Contact()
	// Keys of one node, sender ID of another: rejected.
	f := &dtnpb.Frame{Sender: make([]byte, 16), Body: &dtnpb.Frame_Beacon{Beacon: &dtnpb.Beacon{
		SigningKey: c.SigningKey, KemKey: c.KEMKey.Bytes(), Port: port,
	}}}
	b, err := wire.Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = evil.WriteTo(b, a.eng.conn.LocalAddr())
	_, _ = evil.WriteTo([]byte("not a frame"), a.eng.conn.LocalAddr())
	eventually(t, 2*time.Second, "both counted invalid", func() bool { return a.eng.Stats().FramesInvalid == 2 })
	if len(a.eng.Neighbours()) != 0 {
		t.Fatal("forged beacon created a neighbour")
	}
}
