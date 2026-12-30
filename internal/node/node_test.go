package node

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/bundle"
	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/store"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func newNode(t *testing.T, now func() time.Time) *Node {
	t.Helper()
	id, err := identity.Generate(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "store.db"), store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(id, st, Options{Now: now, Logger: quiet})
}

func TestSendToSelfDelivers(t *testing.T) {
	ctx := context.Background()
	n := newNode(t, nil)
	res, err := n.Send(ctx, n.Identity().Contact(), []byte("note to self"), dtnpb.Priority_PRIORITY_NORMAL, time.Hour)
	if err != nil || res.Outcome != Delivered {
		t.Fatalf("send: %+v %v", res, err)
	}
	inbox, _ := n.Store().Inbox(ctx)
	if len(inbox) != 1 || string(inbox[0].Payload) != "note to self" {
		t.Fatalf("inbox %+v", inbox)
	}
	if st, _ := n.Store().Stats(ctx); st.Bundles != 0 {
		t.Fatal("a delivered bundle was also stored for forwarding")
	}
}

func TestSendToOtherStores(t *testing.T) {
	ctx := context.Background()
	n := newNode(t, nil)
	other, _ := identity.Generate(nil)
	res, err := n.Send(ctx, other.Contact(), []byte("for you"), dtnpb.Priority_PRIORITY_SOS, time.Hour)
	if err != nil || res.Outcome != Stored {
		t.Fatalf("send: %+v %v", res, err)
	}
	if ok, _ := n.Store().Has(ctx, res.ID); !ok {
		t.Fatal("bundle not in store")
	}
	// The stored bytes are a complete, verifiable bundle.
	data, _ := n.Store().Get(ctx, res.ID)
	b := &dtnpb.Bundle{}
	if err := proto.Unmarshal(data, b); err != nil {
		t.Fatal(err)
	}
	if _, err := bundle.Verify(b); err != nil {
		t.Fatalf("stored bundle does not verify: %v", err)
	}
	if inbox, _ := n.Store().Inbox(ctx); len(inbox) != 0 {
		t.Fatal("bundle for someone else reached our inbox")
	}
}

// TestAcceptFromAnotherNode simulates what Phase 2 will do on receipt.
func TestAcceptFromAnotherNode(t *testing.T) {
	ctx := context.Background()
	n := newNode(t, nil)
	sender, _ := identity.Generate(nil)
	b, err := bundle.Create(sender, bundle.Params{
		Destination: n.Identity().Contact(), Priority: dtnpb.Priority_PRIORITY_HIGH,
		Lifetime: time.Hour, Payload: []byte("hello"), Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, out, err := n.Accept(ctx, b); out != Delivered || err != nil {
		t.Fatalf("first accept: %v %v", out, err)
	}
	if _, out, err := n.Accept(ctx, b); out != Duplicate || err != nil {
		t.Fatalf("second accept: %v %v", out, err)
	}
}

func TestAcceptRejectsTampered(t *testing.T) {
	ctx := context.Background()
	n := newNode(t, nil)
	a, _ := identity.Generate(nil)
	z, _ := identity.Generate(nil)
	b, _ := bundle.Create(a, bundle.Params{Destination: z.Contact(), Lifetime: time.Hour, Payload: []byte("x"), Now: time.Now()})
	b.Ciphertext[0] ^= 1
	if _, _, err := n.Accept(ctx, b); !errors.Is(err, bundle.ErrBadSig) {
		t.Fatalf("got %v, want ErrBadSig", err)
	}
	if st, _ := n.Store().Stats(ctx); st.Bundles != 0 {
		t.Fatal("tampered bundle was stored")
	}
}

func TestAcceptDropsExpired(t *testing.T) {
	ctx := context.Background()
	n := newNode(t, nil)
	a, _ := identity.Generate(nil)
	b, _ := bundle.Create(a, bundle.Params{Destination: a.Contact(), Lifetime: time.Second, Payload: []byte("x"), Now: time.Now().Add(-time.Minute)})
	if _, out, err := n.Accept(ctx, b); out != Expired || err != nil {
		t.Fatalf("got %v %v, want Expired", out, err)
	}
}

// TestRunExpiry uses testing/synctest's fake clock (ADR 0002): a bundle with
// a 1-minute lifetime is gone after the sweeper runs past that minute, and
// the test takes milliseconds of real time.
func TestRunExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		n := newNode(t, nil) // time.Now is the bubble's fake clock
		other, _ := identity.Generate(nil)
		res, err := n.Send(ctx, other.Contact(), []byte("short-lived"), dtnpb.Priority_PRIORITY_NORMAL, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		go n.RunExpiry(ctx, 10*time.Second)

		time.Sleep(55 * time.Second)
		synctest.Wait()
		if ok, _ := n.Store().Has(ctx, res.ID); !ok {
			t.Fatal("bundle expired before its lifetime ended")
		}

		time.Sleep(10 * time.Second) // the sweep at t=60s deletes it
		synctest.Wait()
		if ok, _ := n.Store().Has(ctx, res.ID); ok {
			t.Fatal("bundle still stored after its lifetime")
		}
	})
}

func newNodeWith(t *testing.T, opts Options) *Node {
	t.Helper()
	id, err := identity.Generate(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "store.db"), store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	opts.Logger = quiet
	return New(id, st, opts)
}

func TestReceiptsPurgeRelayCopies(t *testing.T) {
	ctx := context.Background()
	src := newNodeWith(t, Options{})
	relay := newNodeWith(t, Options{})
	dst := newNodeWith(t, Options{Receipts: true})

	b, err := bundle.Create(src.Identity(), bundle.Params{Destination: dst.Identity().Contact(), Payload: []byte("hi"), Lifetime: time.Hour, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, out, err := relay.Accept(ctx, b); err != nil || out != Stored {
		t.Fatalf("relay: %v %v", out, err)
	}
	v, out, err := dst.Accept(ctx, b)
	if err != nil || out != Delivered {
		t.Fatalf("destination: %v %v", out, err)
	}
	r, err := dst.Receipt(ctx, v.ID)
	if err != nil || r == nil {
		t.Fatalf("destination issued no receipt: %v", err)
	}

	// A receipt signed by anyone but the destination is refused.
	forged := bundle.CreateReceipt(src.Identity(), v.ID)
	if purged, err := relay.ApplyReceipt(ctx, forged); purged || !errors.Is(err, bundle.ErrBadReceipt) {
		t.Fatalf("forged receipt: purged=%v err=%v", purged, err)
	}
	if ok, _ := relay.Store().Has(ctx, v.ID); !ok {
		t.Fatal("forged receipt deleted the bundle")
	}

	if purged, err := relay.ApplyReceipt(ctx, r); !purged || err != nil {
		t.Fatalf("genuine receipt: purged=%v err=%v", purged, err)
	}
	if ok, _ := relay.Store().Has(ctx, v.ID); ok {
		t.Fatal("bundle still stored after its receipt")
	}
	// The relay keeps the receipt to pass on, and will not take the bundle back.
	if kept, _ := relay.Receipt(ctx, v.ID); kept == nil {
		t.Fatal("relay did not keep the receipt")
	}
	if _, out, _ := relay.Accept(ctx, b); out != Duplicate {
		t.Fatalf("purged bundle accepted again: %v", out)
	}
	// A receipt for a bundle a node never held cannot be checked: ignored.
	if purged, err := src.ApplyReceipt(ctx, r); purged || err != nil {
		t.Fatalf("receipt for an unknown bundle: %v %v", purged, err)
	}
}

func TestSendStampsCopiesAndNotifies(t *testing.T) {
	ctx := context.Background()
	n := newNodeWith(t, Options{InitialCopies: 8})
	calls := 0
	n.OnStored(func() { calls++ })
	other, _ := identity.Generate(nil)
	res, err := n.Send(ctx, other.Contact(), []byte("x"), dtnpb.Priority_PRIORITY_NORMAL, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := n.Store().Entry(ctx, res.ID); e.Copies != 8 {
		t.Fatalf("copies %d, want 8", e.Copies)
	}
	if calls != 1 {
		t.Fatalf("OnStored called %d times", calls)
	}
	if _, err := n.Send(ctx, n.Identity().Contact(), []byte("self"), dtnpb.Priority_PRIORITY_NORMAL, time.Hour); err != nil || calls != 1 {
		t.Fatalf("delivery to self notified the forwarder: calls=%d err=%v", calls, err)
	}
}
