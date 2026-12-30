package bundle

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/wire"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

// receiptDomain separates receipt signatures from bundle signatures made
// with the same key.
const receiptDomain = "dtnd/receipt/v1"

// ErrBadReceipt is returned for a receipt that is malformed, signed by a
// node other than the bundle's destination, or forged.
var ErrBadReceipt = errors.New("bundle: invalid receipt")

func receiptMessage(bundleID []byte) []byte {
	return append([]byte(receiptDomain), bundleID...)
}

// CreateReceipt is called by a bundle's destination once the bundle is
// delivered. It proves delivery to any relay that holds the bundle (ADR 0011).
func CreateReceipt(dst *identity.Identity, bundleID []byte) *dtnpb.Receipt {
	c := dst.Contact()
	return &dtnpb.Receipt{
		BundleId: bundleID, SigningKey: c.SigningKey, KemKey: c.KEMKey.Bytes(),
		Signature: dst.Sign(receiptMessage(bundleID)),
	}
}

// VerifyReceipt checks that r is a receipt for bundleID signed by the node
// whose ID is destination. A relay calls it with the destination from the
// header of the bundle it holds, so a node cannot purge bundles addressed to
// anyone but itself.
func VerifyReceipt(r *dtnpb.Receipt, bundleID, destination []byte) error {
	if !bytes.Equal(r.GetBundleId(), bundleID) || len(bundleID) != wire.IDSize {
		return fmt.Errorf("%w: names another bundle", ErrBadReceipt)
	}
	if len(r.GetSignature()) != wire.SignatureSize {
		return fmt.Errorf("%w: signature is %d bytes", ErrBadReceipt, len(r.GetSignature()))
	}
	signer, err := identity.ContactFromKeys(r.GetSigningKey(), r.GetKemKey())
	if err != nil {
		return fmt.Errorf("%w: signer keys: %w", ErrBadReceipt, err)
	}
	if !bytes.Equal(signer.NodeID(), destination) {
		return fmt.Errorf("%w: not signed by the bundle's destination", ErrBadReceipt)
	}
	if !ed25519.Verify(signer.SigningKey, receiptMessage(bundleID), r.GetSignature()) {
		return fmt.Errorf("%w: bad signature", ErrBadReceipt)
	}
	return nil
}
