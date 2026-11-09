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
	// Offer reports whether bundle e may be offered to the neighbour peer.
	Offer(e store.Entry, peer []byte) bool
	// Forwarded is called once peer has acknowledged storing (or delivering)
	// e. It reports whether this node should delete its own copy.
	Forwarded(e store.Entry, peer []byte) (dropLocal bool)
}

// Direct is Direct Delivery: the source carries a bundle until it meets the
// destination, and hands it to nobody else. Lower bound on delivery, minimum
// overhead.
type Direct struct{}

func (Direct) Name() string { return "direct" }

func (Direct) Offer(e store.Entry, peer []byte) bool { return bytes.Equal(e.Destination, peer) }

func (Direct) Forwarded(store.Entry, []byte) bool { return true }

// Epidemic copies every bundle to every neighbour that lacks it (Vahdat and
// Becker 2000). Upper bound on delivery, maximum overhead. A node drops its
// copy only once the destination itself has it; other relays keep carrying
// theirs until the lifetime ends (delivery receipts are Phase 3).
type Epidemic struct{}

func (Epidemic) Name() string { return "epidemic" }

func (Epidemic) Offer(store.Entry, []byte) bool { return true }

func (Epidemic) Forwarded(e store.Entry, peer []byte) bool { return bytes.Equal(e.Destination, peer) }

// Names lists the strategies Parse accepts.
var Names = []string{"direct", "epidemic"}

// Parse returns the router called name.
func Parse(name string) (Router, error) {
	switch strings.ToLower(name) {
	case "direct":
		return Direct{}, nil
	case "epidemic":
		return Epidemic{}, nil
	default:
		return nil, fmt.Errorf("unknown router %q (want %s)", name, strings.Join(Names, " or "))
	}
}
