// Package netsim is an in-memory datagram network for tests: many nodes,
// broadcast, random loss and per-link cuts, without sockets or root.
//
// Endpoints implement net.PacketConn and use *net.UDPAddr addresses, so the
// convergence layer runs unchanged on it. It is deliberately simple: no
// delay, no reordering beyond what goroutine scheduling gives, and a full
// receive queue drops datagrams the way a full socket buffer does. Delay and
// realistic loss are the Docker testbed's job (ADR 0010).
package netsim

import (
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"
)

// queueLen is each endpoint's receive buffer, in datagrams.
const queueLen = 512

// Network connects endpoints.
type Network struct {
	mu    sync.Mutex
	ends  map[netip.AddrPort]*Conn
	cut   map[[2]netip.Addr]bool
	loss  float64
	rng   *rand.Rand
	stats Stats
}

// Stats counts datagrams on the whole network.
type Stats struct {
	Sent, Delivered, Lost, Cut, Overflow int
}

// New returns an empty network whose loss decisions come from seed.
func New(seed uint64) *Network {
	return &Network{
		ends: map[netip.AddrPort]*Conn{},
		cut:  map[[2]netip.Addr]bool{},
		rng:  rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), //nolint:gosec // seeded on purpose: reproducible loss
	}
}

// Listen opens an endpoint at addr, e.g. "10.0.0.1:49556".
func (n *Network) Listen(addr string) (*Conn, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ends[ap] != nil {
		return nil, errors.New("netsim: address in use: " + addr)
	}
	c := &Conn{net: n, addr: ap, in: make(chan datagram, queueLen), closed: make(chan struct{})}
	n.ends[ap] = c
	return c, nil
}

// SetLoss makes each datagram, independently per receiver, lost with probability p.
func (n *Network) SetLoss(p float64) {
	n.mu.Lock()
	n.loss = p
	n.mu.Unlock()
}

// Cut silently drops everything between hosts a and b, in both directions,
// like the testbed's iptables DROP rules.
func (n *Network) Cut(a, b string) { n.setCut(a, b, true) }

// Heal undoes Cut.
func (n *Network) Heal(a, b string) { n.setCut(a, b, false) }

func (n *Network) setCut(a, b string, v bool) {
	x, y := netip.MustParseAddr(a), netip.MustParseAddr(b)
	n.mu.Lock()
	defer n.mu.Unlock()
	if v {
		n.cut[[2]netip.Addr{x, y}], n.cut[[2]netip.Addr{y, x}] = true, true
	} else {
		delete(n.cut, [2]netip.Addr{x, y})
		delete(n.cut, [2]netip.Addr{y, x})
	}
}

// Stats returns the network-wide counters.
func (n *Network) Stats() Stats {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.stats
}

// broadcast is the limited broadcast address; a datagram sent to it reaches
// every other endpoint on the same port.
var broadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})

func (n *Network) send(from netip.AddrPort, to netip.AddrPort, b []byte) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stats.Sent++
	var targets []*Conn
	if to.Addr() == broadcast {
		for ap, c := range n.ends {
			if ap.Port() == to.Port() && ap != from {
				targets = append(targets, c)
			}
		}
	} else if c := n.ends[to]; c != nil {
		targets = append(targets, c)
	}
	for _, c := range targets {
		switch {
		case n.cut[[2]netip.Addr{from.Addr(), c.addr.Addr()}]:
			n.stats.Cut++
		case n.loss > 0 && n.rng.Float64() < n.loss:
			n.stats.Lost++
		default:
			select {
			case c.in <- datagram{from: from, data: append([]byte(nil), b...)}:
				n.stats.Delivered++
			default:
				n.stats.Overflow++
			}
		}
	}
}

type datagram struct {
	from netip.AddrPort
	data []byte
}

// Conn is one endpoint. It implements net.PacketConn; deadlines apply to reads only.
type Conn struct {
	net       *Network
	addr      netip.AddrPort
	in        chan datagram
	closeOnce sync.Once
	closed    chan struct{}

	mu       sync.Mutex
	deadline time.Time
}

var _ net.PacketConn = (*Conn)(nil)

// ReadFrom blocks until a datagram arrives, the read deadline passes, or the
// endpoint is closed.
func (c *Conn) ReadFrom(p []byte) (int, net.Addr, error) {
	c.mu.Lock()
	dl := c.deadline
	c.mu.Unlock()
	var timeout <-chan time.Time
	if !dl.IsZero() {
		t := time.NewTimer(time.Until(dl))
		defer t.Stop()
		timeout = t.C
	}
	select {
	case d := <-c.in:
		return copy(p, d.data), net.UDPAddrFromAddrPort(d.from), nil
	case <-c.closed:
		return 0, nil, net.ErrClosed
	case <-timeout:
		return 0, nil, os.ErrDeadlineExceeded
	}
}

// WriteTo sends p to addr, which must be a *net.UDPAddr.
func (c *Conn) WriteTo(p []byte, addr net.Addr) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	u, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, errors.New("netsim: address is not a *net.UDPAddr")
	}
	to := u.AddrPort()
	// net.IP values are often the 16-byte IPv4-in-IPv6 form; compare as IPv4.
	c.net.send(c.addr, netip.AddrPortFrom(to.Addr().Unmap(), to.Port()), p)
	return len(p), nil
}

// Close closes the endpoint and frees its address.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
		c.net.mu.Lock()
		delete(c.net.ends, c.addr)
		c.net.mu.Unlock()
	})
	return nil
}

// LocalAddr returns the endpoint's address.
func (c *Conn) LocalAddr() net.Addr { return net.UDPAddrFromAddrPort(c.addr) }

func (c *Conn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

func (c *Conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *Conn) SetWriteDeadline(time.Time) error { return nil }
