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

// TestRelayOverRealUDP is the Phase 2 exit criterion on one machine: three
// daemons in a line, a—b—c, where a and c never hear each other. A message
// from a to c arrives through b, over real UDP sockets, driven only through
// the public API.
func TestRelayOverRealUDP(t *testing.T) {
	if testing.Short() {
		t.Skip("starts subprocesses")
	}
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
		ds = append(ds, startDaemon(t, dir, "-listen", addr(i), "-beacon-to", beaconTo, "-beacon-interval", "200ms"))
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

	peers, err := b.client.Peers(ctx)
	if err != nil || len(peers.Neighbours) != 2 || peers.Router != "epidemic" || peers.Stats.BundlesReceived != 1 || peers.Stats.BundlesAcked != 1 {
		t.Fatalf("b's view: %+v %v", peers, err)
	}
	aPeers, err := a.client.Peers(ctx)
	if err != nil || len(aPeers.Neighbours) != 1 {
		t.Fatalf("a heard more than b: %+v %v", aPeers, err)
	}
}
