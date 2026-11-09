package netsim

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

func listen(t *testing.T, n *Network, addr string) *Conn {
	t.Helper()
	c, err := n.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// recv returns the next datagram's payload, or "" after a short wait.
func recv(t *testing.T, c *Conn) string {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	buf := make([]byte, 64)
	k, _, err := c.ReadFrom(buf)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(buf[:k])
}

func TestUnicastBroadcastAndCut(t *testing.T) {
	n := New(1)
	a := listen(t, n, "10.0.0.1:7")
	b := listen(t, n, "10.0.0.2:7")
	c := listen(t, n, "10.0.0.3:7")
	other := listen(t, n, "10.0.0.4:8")

	if _, err := a.WriteTo([]byte("uni"), b.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, b); got != "uni" {
		t.Fatalf("unicast: got %q", got)
	}

	bcast := &net.UDPAddr{IP: net.IPv4bcast, Port: 7}
	_, _ = a.WriteTo([]byte("all"), bcast)
	if recv(t, b) != "all" || recv(t, c) != "all" {
		t.Fatal("broadcast did not reach every endpoint on the port")
	}
	if recv(t, a) != "" || recv(t, other) != "" {
		t.Fatal("broadcast reached the sender or another port")
	}

	n.Cut("10.0.0.1", "10.0.0.3")
	_, _ = a.WriteTo([]byte("cut"), bcast)
	_, _ = c.WriteTo([]byte("back"), a.LocalAddr())
	if recv(t, b) != "cut" || recv(t, c) != "" || recv(t, a) != "" {
		t.Fatal("cut is not symmetric or not selective")
	}
	n.Heal("10.0.0.3", "10.0.0.1")
	_, _ = c.WriteTo([]byte("healed"), a.LocalAddr())
	if recv(t, a) != "healed" {
		t.Fatal("heal did not restore the link")
	}
}

func TestLossRate(t *testing.T) {
	n := New(42)
	n.SetLoss(0.3)
	a := listen(t, n, "10.0.0.1:7")
	b := listen(t, n, "10.0.0.2:7")
	const total = 400 // below the queue length, so nothing overflows
	for range total {
		_, _ = a.WriteTo([]byte("x"), b.LocalAddr())
	}
	st := n.Stats()
	if st.Lost+st.Delivered != total || st.Lost < 90 || st.Lost > 150 {
		t.Fatalf("30%% loss over %d datagrams gave %+v", total, st)
	}
}

func TestCloseUnblocksRead(t *testing.T) {
	n := New(1)
	a, _ := n.Listen("10.0.0.1:7")
	done := make(chan error)
	go func() { _, _, err := a.ReadFrom(make([]byte, 8)); done <- err }()
	a.Close()
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("ReadFrom after Close: %v", err)
	}
	if _, err := n.Listen("10.0.0.1:7"); err != nil {
		t.Fatalf("address not freed: %v", err)
	}
}
