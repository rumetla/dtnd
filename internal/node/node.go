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
	"sync/atomic"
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
	id       *identity.Identity
	store    store.Store
	now      func() time.Time
	log      *slog.Logger
	copies   uint32
	receipts bool
	onStored atomic.Pointer[func()]
}

// Options configure a Node. Zero values pick defaults.
type Options struct {
	Now    func() time.Time // defaults to time.Now
	Logger *slog.Logger     // defaults to slog.Default()
	// InitialCopies is the Spray-and-Wait budget of bundles this node
	// creates (routing.Router.InitialCopies); 0 when copies are not counted.
	InitialCopies uint32
	// Receipts makes the node sign a delivery receipt for every bundle
	// delivered to it (ADR 0011).
	Receipts bool
}

// New returns a node using id and st.
func New(id *identity.Identity, st store.Store, opts Options) *Node {
	n := &Node{id: id, store: st, now: opts.Now, log: opts.Logger, copies: opts.InitialCopies, receipts: opts.Receipts}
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

// OnStored registers f to be called after every bundle newly stored for
// forwarding, so the convergence layer can offer it without waiting for the
// next beacon. f must not block.
func (n *Node) OnStored(f func()) { n.onStored.Store(&f) }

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
	b.CopiesLeft = n.copies // unsigned: changes at every hand-over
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
// bundle.ErrBadSig; the bundle is never stored in that case. A bundle with a
// delivery receipt on file is a Duplicate: it already arrived.
func (n *Node) Accept(ctx context.Context, b *dtnpb.Bundle) (*bundle.Verified, Outcome, error) {
	v, err := bundle.Verify(b)
	if err != nil {
		return nil, 0, err
	}
	now := n.now()
	if v.Expired(now) {
		return v, Expired, nil
	}
	if rs, err := n.store.Receipts(ctx, [][]byte{v.ID}); err != nil {
		return v, 0, err
	} else if rs[string(v.ID)] != nil {
		return v, Duplicate, nil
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
		if n.receipts {
			// Also for duplicates: the earlier receipt may predate -receipts.
			if err := n.storeReceipt(ctx, bundle.CreateReceipt(n.id, v.ID), v.ExpiresAt()); err != nil {
				return v, 0, err
			}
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
		Destination: v.Header.GetDestination(), Copies: b.GetCopiesLeft(),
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
	n.log.Info("bundle stored", "id", identity.FormatID(v.ID), "destination", identity.FormatID(v.Header.GetDestination()), "priority", v.Priority().String(), "copies", b.GetCopiesLeft())
	if f := n.onStored.Load(); f != nil {
		(*f)()
	}
	return v, Stored, nil
}

func (n *Node) storeReceipt(ctx context.Context, r *dtnpb.Receipt, expires time.Time) error {
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	_, err = n.store.PutReceipt(ctx, r.GetBundleId(), data, expires)
	return err
}

// Receipt returns the delivery receipt on file for a bundle, or nil.
func (n *Node) Receipt(ctx context.Context, id []byte) (*dtnpb.Receipt, error) {
	rs, err := n.ReceiptsFor(ctx, [][]byte{id})
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return rs[0], nil
}

// ReceiptsFor returns the receipts on file for those of ids that have one.
func (n *Node) ReceiptsFor(ctx context.Context, ids [][]byte) ([]*dtnpb.Receipt, error) {
	raw, err := n.store.Receipts(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []*dtnpb.Receipt
	for _, id := range ids {
		data := raw[string(id)]
		if data == nil {
			continue
		}
		r := &dtnpb.Receipt{}
		if err := proto.Unmarshal(data, r); err != nil {
			return nil, fmt.Errorf("node: stored receipt unreadable: %w", err)
		}
		out = append(out, r)
	}
	return out, nil
}

// ApplyReceipt checks a delivery receipt against the bundle it names and,
// if it is genuine, deletes this node's copy and keeps the receipt to pass
// on. It reports whether a copy was purged. A receipt for a bundle this node
// does not hold is ignored: without the bundle's header it cannot be
// checked against the destination (ADR 0011).
func (n *Node) ApplyReceipt(ctx context.Context, r *dtnpb.Receipt) (bool, error) {
	e, err := n.store.Entry(ctx, r.GetBundleId())
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := bundle.VerifyReceipt(r, e.ID, e.Destination); err != nil {
		return false, err
	}
	if err := n.storeReceipt(ctx, r, e.Expires); err != nil {
		return false, err
	}
	if err := n.store.Delete(ctx, e.ID); err != nil {
		return false, err
	}
	n.log.Info("bundle purged by delivery receipt", "id", identity.FormatID(e.ID))
	return true, nil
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
