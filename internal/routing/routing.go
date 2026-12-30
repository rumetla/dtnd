// Package routing decides which stored bundles a node hands to a neighbour
// and whether it keeps its own copy afterwards (ADR 0009).
//
// Routers only decide; moving bytes is the convergence layer's job
// (internal/cl), and ordering by priority is the store's (store.IDs).
package routing

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/rumetla/dtnd/internal/store"
)

// Router is a forwarding strategy.
type Router interface {
	// Name is the strategy's flag value.
	Name() string
	// InitialCopies is the copy budget of a bundle this node creates
	// (Spray-and-Wait's L); 0 for routers that do not count copies.
	InitialCopies() uint32
	// Offer reports whether bundle e may be offered to the neighbour peer.
	// e.Copies is this node's current budget for it.
	Offer(e store.Entry, peer []byte) bool
	// Handover decides what sending e to peer does to the copy budget. The
	// engine applies Keep before sending and restores it if the transfer
	// fails, so concurrent hand-overs of one bundle never overspend.
	Handover(e store.Entry, peer []byte) Handover
}

// Handover is the outcome of giving one bundle to one neighbour.
type Handover struct {
	Give      uint32 // copy budget carried by the copy sent to the neighbour
	Keep      uint32 // this node's budget afterwards
	DropLocal bool   // delete this node's copy once the neighbour acknowledged
}

// Direct is Direct Delivery: the source carries a bundle until it meets the
// destination, and hands it to nobody else. Lower bound on delivery, minimum
// overhead.
type Direct struct{}

func (Direct) Name() string          { return "direct" }
func (Direct) InitialCopies() uint32 { return 0 }

func (Direct) Offer(e store.Entry, peer []byte) bool { return bytes.Equal(e.Destination, peer) }

func (Direct) Handover(store.Entry, []byte) Handover { return Handover{DropLocal: true} }

// Epidemic copies every bundle to every neighbour that lacks it (Vahdat and
// Becker 2000). Upper bound on delivery, maximum overhead. A node drops its
// copy only once the destination itself has it; delivery receipts (ADR 0011)
// purge the other relays' copies.
type Epidemic struct{}

func (Epidemic) Name() string          { return "epidemic" }
func (Epidemic) InitialCopies() uint32 { return 0 }

func (Epidemic) Offer(store.Entry, []byte) bool { return true }

func (Epidemic) Handover(e store.Entry, peer []byte) Handover {
	return Handover{Keep: e.Copies, DropLocal: bytes.Equal(e.Destination, peer)}
}

// SprayAndWait is Binary Spray-and-Wait (Spyropoulos, Psounis and
// Raghavendra 2008). The source starts with L copies. A node holding n > 1
// copies gives floor(n/2) to each neighbour it meets and keeps the rest; a
// node holding one copy waits until it meets the destination. At most L
// nodes ever carry the bundle.
type SprayAndWait struct {
	L uint32
}

func (s SprayAndWait) Name() string          { return "spray-and-wait" }
func (s SprayAndWait) InitialCopies() uint32 { return s.L }

// copies treats 0 (a bundle from a router that does not count copies) as one
// copy: carry it, hand it only to its destination.
func copies(e store.Entry) uint32 { return max(e.Copies, 1) }

func (s SprayAndWait) Offer(e store.Entry, peer []byte) bool {
	return bytes.Equal(e.Destination, peer) || copies(e) > 1
}

func (s SprayAndWait) Handover(e store.Entry, peer []byte) Handover {
	if bytes.Equal(e.Destination, peer) {
		return Handover{Give: 1, Keep: e.Copies, DropLocal: true}
	}
	n := copies(e)
	return Handover{Give: n / 2, Keep: n - n/2}
}

// Names lists the strategies Parse accepts.
var Names = []string{"direct", "epidemic", "spray-and-wait"}

// DefaultCopies is Spray-and-Wait's default L; ADR 0009 reports L = 4 and 8.
const DefaultCopies = 8

// Parse returns the router called name. copies is Spray-and-Wait's L and is
// ignored by the other routers.
func Parse(name string, copies uint32) (Router, error) {
	switch strings.ToLower(name) {
	case "direct":
		return Direct{}, nil
	case "epidemic":
		return Epidemic{}, nil
	case "spray-and-wait":
		if copies < 2 {
			return nil, fmt.Errorf("spray-and-wait needs at least 2 copies, got %d (1 copy is direct delivery)", copies)
		}
		return SprayAndWait{L: copies}, nil
	default:
		return nil, fmt.Errorf("unknown router %q (want %s)", name, strings.Join(Names, ", "))
	}
}
