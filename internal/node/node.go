// Package node is the daemon's core: it creates bundles for local senders,
// accepts bundles from anywhere (local or, from Phase 2, the network),
// delivers those addressed to this node and stores the rest for forwarding.
package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/bundle"
	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/store"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

// Node is one dtnd instance. Its methods are safe for concurrent use as long
// as the Store is (store.SQLite serializes access).
type Node struct {
	id    *identity.Identity
	store store.Store
	now   func() time.Time
	log   *slog.Logger
}

// Options configure a Node. Zero values pick defaults.
type Options struct {
	Now    func() time.Time // defaults to time.Now
	Logger *slog.Logger     // defaults to slog.Default()
}

// New returns a node using id and st.
func New(id *identity.Identity, st store.Store, opts Options) *Node {
	n := &Node{id: id, store: st, now: opts.Now, log: opts.Logger}
	if n.now == nil {
		n.now = time.Now
	}
	if n.log == nil {
		n.log = slog.Default()
	}
	return n
}

// Identity returns the node's identity.
func (n *Node) Identity() *identity.Identity { return n.id }

// Store returns the node's store.
func (n *Node) Store() store.Store { return n.store }

// Outcome says what Accept did with a bundle.
type Outcome int

const (
	Delivered    Outcome = iota + 1 // addressed to us; payload is in the inbox
	Duplicate                       // already delivered or already stored
	Stored                          // stored for forwarding
	Expired                         // lifetime already over; dropped
	RejectedFull                    // store full and the bundle ranks lowest
)

func (o Outcome) String() string {
	switch o {
	case Delivered:
		return "delivered"
	case Duplicate:
		return "duplicate"
	case Stored:
		return "stored"
	case Expired:
		return "expired"
	case RejectedFull:
		return "rejected-full"
	default:
		return fmt.Sprintf("Outcome(%d)", int(o))
	}
}

// SendResult is returned by Send.
type SendResult struct {
	ID      []byte
	Outcome Outcome
}

// Send creates a bundle from this node to dst and accepts it locally:
// delivered at once if dst is this node, otherwise stored for forwarding.
func (n *Node) Send(ctx context.Context, dst identity.Contact, payload []byte, prio dtnpb.Priority, lifetime time.Duration) (SendResult, error) {
	b, err := bundle.Create(n.id, bundle.Params{
		Destination: dst, Priority: prio, Lifetime: lifetime, Payload: payload, Now: n.now(),
	})
	if err != nil {
		return SendResult{}, err
	}
	v, out, err := n.Accept(ctx, b)
	if err != nil {
		return SendResult{}, err
	}
	if out == RejectedFull {
		return SendResult{ID: v.ID, Outcome: out}, fmt.Errorf("node: %w", store.ErrFull)
	}
	return SendResult{ID: v.ID, Outcome: out}, nil
}

// Accept verifies a bundle and then delivers it, stores it, or drops it.
// Verification failures are returned as errors wrapping bundle.ErrInvalid or
// bundle.ErrBadSig; the bundle is never stored in that case.
func (n *Node) Accept(ctx context.Context, b *dtnpb.Bundle) (*bundle.Verified, Outcome, error) {
	v, err := bundle.Verify(b)
	if err != nil {
		return nil, 0, err
	}
	now := n.now()
	if v.Expired(now) {
		return v, Expired, nil
	}

	if bytes.Equal(v.Header.GetDestination(), n.id.NodeID()) {
		payload, err := bundle.Open(n.id, b, v)
		if err != nil {
			return v, 0, err
		}
		fresh, err := n.store.Deliver(ctx, store.Message{
			ID: v.ID, Source: v.Header.GetSource(), Priority: int32(v.Priority()),
			Created: v.Created(), Received: now, Payload: payload,
		})
		if err != nil {
			return v, 0, err
		}
		if !fresh {
			return v, Duplicate, nil
		}
		n.log.Info("bundle delivered", "id", identity.FormatID(v.ID), "source", identity.FormatID(v.Header.GetSource()), "priority", v.Priority().String())
		return v, Delivered, nil
	}

	data, err := proto.Marshal(b)
	if err != nil {
		return v, 0, err
	}
	res, err := n.store.Put(ctx, store.Meta{
		ID: v.ID, Priority: int32(v.Priority()), Created: v.Created(), Expires: v.ExpiresAt(),
		Destination: v.Header.GetDestination(),
	}, data, now)
	if errors.Is(err, store.ErrFull) {
		n.log.Warn("bundle rejected, store full", "id", identity.FormatID(v.ID), "priority", v.Priority().String())
		return v, RejectedFull, nil
	}
	if err != nil {
		return v, 0, err
	}
	for _, id := range res.Evicted {
		n.log.Info("bundle evicted", "id", identity.FormatID(id), "for", identity.FormatID(v.ID))
	}
	if !res.Stored {
		return v, Duplicate, nil
	}
	n.log.Info("bundle stored", "id", identity.FormatID(v.ID), "destination", identity.FormatID(v.Header.GetDestination()), "priority", v.Priority().String())
	return v, Stored, nil
}

// ExpireOnce deletes expired bundles and returns how many were deleted.
func (n *Node) ExpireOnce(ctx context.Context) (int, error) {
	k, err := n.store.DeleteExpired(ctx, n.now())
	if k > 0 {
		n.log.Info("bundles expired", "count", k)
	}
	return k, err
}

// RunExpiry calls ExpireOnce every interval until ctx is done.
func (n *Node) RunExpiry(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := n.ExpireOnce(ctx); err != nil && ctx.Err() == nil {
				n.log.Error("expiry sweep failed", "err", err)
			}
		}
	}
}
