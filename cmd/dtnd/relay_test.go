package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/rumetla/dtnd/internal/api"
)

// freePorts reserves n localhost UDP ports and releases them, so daemons can
// be told each other's addresses before they start.
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	var ports []int
	var conns []net.PacketConn
	for range n {
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		ports = append(ports, c.LocalAddr().(*net.UDPAddr).Port)
	}
	for _, c := range conns {
		c.Close()
	}
	return ports
}

// TestRelayOverRealUDP is the Phase 2 exit criterion on one machine, for
// each router that relays: three daemons in a line, a—b—c, where a and c
// never hear each other. A message from a to c arrives through b, over real
// UDP sockets, driven only through the public API; c's delivery receipt
// then clears the copies on b and a.
func TestRelayOverRealUDP(t *testing.T) {
	if testing.Short() {
		t.Skip("starts subprocesses")
	}
	for _, router := range []string{"epidemic", "spray-and-wait"} {
		t.Run(router, func(t *testing.T) { relayOverRealUDP(t, router) })
	}
}

func relayOverRealUDP(t *testing.T, router string) {
	ctx := context.Background()
	p := freePorts(t, 3)
	addr := func(i int) string { return fmt.Sprintf("127.0.0.1:%d", p[i]) }
	var ds []*daemon
	for i, beaconTo := range []string{addr(1), addr(0) + "," + addr(2), addr(1)} {
		dir, err := os.MkdirTemp("", "dtnd")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		ds = append(ds, startDaemon(t, dir, "-listen", addr(i), "-beacon-to", beaconTo, "-beacon-interval", "200ms", "-router", router, "-copies", "4"))
	}
	a, b, c := ds[0], ds[1], ds[2]

	cMe, err := c.client.WhoAmI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sent, err := a.client.Send(ctx, api.SendRequest{To: cMe.Contact, Text: "water at the school", Priority: "high"})
	if err != nil || sent.Outcome != "stored" {
		t.Fatalf("send: %+v %v", sent, err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		inbox, err := c.client.Inbox(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(inbox) == 1 {
			if inbox[0].ID != sent.ID || inbox[0].Text != "water at the school" || inbox[0].Priority != "high" {
				t.Fatalf("c received %+v", inbox[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("message did not reach c through b")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// c reports the delivery a moment before b has processed c's Ack.
	var peers api.Peers
	for deadline := time.Now().Add(5 * time.Second); ; {
		peers, err = b.client.Peers(ctx)
		if err == nil && len(peers.Neighbours) == 2 && peers.Router == router && peers.Stats.BundlesReceived == 1 && peers.Stats.BundlesAcked == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("b's view: %+v %v", peers, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// The receipt retraces the path: c issues it, b gets it in c's Ack and
	// drops its copy, then passes it back to a, which drops the source copy.
	// Every node ends with no copy and one receipt.
	for name, d := range map[string]*daemon{"a": a, "b": b, "c": c} {
		var info api.StoreInfo
		for deadline := time.Now().Add(5 * time.Second); ; {
			info, err = d.client.Store(ctx)
			if err == nil && info.Receipts == 1 && info.Bundles == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s's store: %+v %v", name, info, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	aPeers, err := a.client.Peers(ctx)
	if err != nil || len(aPeers.Neighbours) != 1 {
		t.Fatalf("a heard more than b: %+v %v", aPeers, err)
	}
}
