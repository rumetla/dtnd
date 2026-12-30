package bundle

import (
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/wire"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

func TestReceipt(t *testing.T) {
	dst, _ := identity.Generate(nil)
	other, _ := identity.Generate(nil)
	id := wire.BundleID([]byte("some header"))
	r := CreateReceipt(dst, id)

	if err := VerifyReceipt(r, id, dst.NodeID()); err != nil {
		t.Fatalf("valid receipt rejected: %v", err)
	}
	// A receipt is only good for the bundle and destination it names.
	if err := VerifyReceipt(r, wire.BundleID([]byte("another")), dst.NodeID()); !errors.Is(err, ErrBadReceipt) {
		t.Errorf("other bundle: %v", err)
	}
	// Someone who is not the destination cannot purge the bundle, even with
	// a correctly signed receipt of their own.
	forged := CreateReceipt(other, id)
	if err := VerifyReceipt(forged, id, dst.NodeID()); !errors.Is(err, ErrBadReceipt) {
		t.Errorf("receipt from a non-destination accepted: %v", err)
	}
	// Destination's keys with someone else's signature.
	mixed := proto.Clone(r).(*dtnpb.Receipt)
	mixed.Signature = forged.GetSignature()
	if err := VerifyReceipt(mixed, id, dst.NodeID()); !errors.Is(err, ErrBadReceipt) {
		t.Errorf("borrowed signature accepted: %v", err)
	}
	// Any flipped byte in the signature fails.
	for i := range r.GetSignature() {
		bad := proto.Clone(r).(*dtnpb.Receipt)
		bad.Signature[i] ^= 1
		if VerifyReceipt(bad, id, dst.NodeID()) == nil {
			t.Fatalf("flipped signature byte %d accepted", i)
		}
	}
	// A bundle signature cannot be replayed as a receipt (different domain).
	b, err := Create(other, Params{Destination: dst.Contact(), Payload: []byte("x"), Lifetime: time.Hour, Now: t0})
	if err != nil {
		t.Fatal(err)
	}
	replay := proto.Clone(r).(*dtnpb.Receipt)
	replay.Signature = b.GetSignature()
	if VerifyReceipt(replay, id, dst.NodeID()) == nil {
		t.Fatal("bundle signature accepted as a receipt")
	}
}
