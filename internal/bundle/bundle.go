// Package bundle creates, verifies and opens bundles (ADR 0006).
//
//   - Create: the source encrypts the payload to the destination with HPKE
//     (RFC 9180, Base mode, DHKEM(X25519, HKDF-SHA256) / HKDF-SHA256 /
//     ChaCha20Poly1305) and signs header and ciphertext with Ed25519.
//   - Verify: any relay checks structure, that the source ID matches the
//     source's keys, and the signature. It needs no keys of its own.
//   - Open: only the destination can decrypt.
package bundle

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/wire"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

// domain separates dtnd bundle signatures and HPKE keys from any other use
// of the same keys.
const domain = "dtnd/bundle/v1"

// MaxCreatedMs bounds header timestamps so that every time computation fits
// in an int64 (and in SQLite's INTEGER). 2^62 ms is about 146 million years.
const MaxCreatedMs = 1 << 62

var (
	ErrInvalid     = errors.New("bundle: invalid")
	ErrBadSig      = errors.New("bundle: bad signature")
	ErrNotForMe    = errors.New("bundle: not addressed to this node")
	ErrDecrypt     = errors.New("bundle: payload does not decrypt")
	ErrTooLarge    = errors.New("bundle: payload too large")
	ErrBadLifetime = errors.New("bundle: lifetime out of range")
)

func suite() (hpke.KDF, hpke.AEAD) { return hpke.HKDFSHA256(), hpke.ChaCha20Poly1305() }

// Params describe a bundle to create.
type Params struct {
	Destination identity.Contact
	Priority    dtnpb.Priority
	Lifetime    time.Duration // whole seconds, 1 s to about 136 years
	Payload     []byte        // at most wire.MaxPlaintextSize bytes
	Now         time.Time
}

// Create builds a signed, encrypted bundle from src to p.Destination.
func Create(src *identity.Identity, p Params) (*dtnpb.Bundle, error) {
	if len(p.Payload) > wire.MaxPlaintextSize {
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrTooLarge, len(p.Payload), wire.MaxPlaintextSize)
	}
	lifetime := p.Lifetime / time.Second
	if lifetime < 1 || lifetime > math.MaxUint32 {
		return nil, fmt.Errorf("%w: %v", ErrBadLifetime, p.Lifetime)
	}
	if !validPriority(p.Priority) {
		return nil, fmt.Errorf("%w: priority %v", ErrInvalid, p.Priority)
	}
	created := p.Now.UnixMilli()
	if created < 0 || created > MaxCreatedMs {
		return nil, fmt.Errorf("%w: creation time %v", ErrInvalid, p.Now)
	}

	// The sequence number only has to make (source, created, sequence) unique.
	// A random 64-bit value does that without persisting a counter, and keeps
	// working if the clock jumps backwards (ADR 0007).
	var seq [8]byte
	if _, err := rand.Read(seq[:]); err != nil {
		return nil, err
	}

	srcContact := src.Contact()
	header, err := proto.Marshal(&dtnpb.BundleHeader{
		Source:           srcContact.NodeID(),
		Destination:      p.Destination.NodeID(),
		CreatedUnixMs:    uint64(created), //nolint:gosec // checked non-negative above
		Sequence:         binary.BigEndian.Uint64(seq[:]),
		LifetimeS:        uint32(lifetime), //nolint:gosec // checked against MaxUint32 above
		Priority:         p.Priority,
		SourceSigningKey: srcContact.SigningKey,
		SourceKemKey:     srcContact.KEMKey.Bytes(),
	})
	if err != nil {
		return nil, err
	}

	pk, err := hpke.NewDHKEMPublicKey(p.Destination.KEMKey)
	if err != nil {
		return nil, err
	}
	kdf, aead := suite()
	enc, sender, err := hpke.NewSender(pk, kdf, aead, []byte(domain))
	if err != nil {
		return nil, err
	}
	// The header is the AEAD associated data: the ciphertext only decrypts
	// under the header it was created with.
	ct, err := sender.Seal(header, p.Payload)
	if err != nil {
		return nil, err
	}

	return &dtnpb.Bundle{
		Header:          header,
		EncapsulatedKey: enc,
		Ciphertext:      ct,
		Signature:       src.Sign(signedMessage(header, enc, ct)),
	}, nil
}

// signedMessage is the exact byte string the source signs.
func signedMessage(header, enc, ct []byte) []byte {
	m := make([]byte, 0, len(domain)+2*binary.MaxVarintLen64+len(header)+len(enc)+len(ct))
	m = append(m, domain...)
	m = binary.AppendUvarint(m, uint64(len(header)))
	m = append(m, header...)
	m = binary.AppendUvarint(m, uint64(len(enc)))
	m = append(m, enc...)
	return append(m, ct...)
}

func validPriority(p dtnpb.Priority) bool {
	return p >= dtnpb.Priority_PRIORITY_UNSPECIFIED && p <= dtnpb.Priority_PRIORITY_SOS
}

// Verified is a bundle whose structure and signature have been checked.
type Verified struct {
	ID     []byte
	Header *dtnpb.BundleHeader
	Source identity.Contact
}

// Created returns the source's creation time.
func (v *Verified) Created() time.Time {
	return time.UnixMilli(int64(v.Header.GetCreatedUnixMs())) //nolint:gosec // bounded by MaxCreatedMs in Verify
}

// ExpiresAt returns the time after which every node deletes the bundle.
func (v *Verified) ExpiresAt() time.Time {
	return v.Created().Add(time.Duration(v.Header.GetLifetimeS()) * time.Second)
}

// Expired reports whether the bundle's lifetime has passed at now.
func (v *Verified) Expired(now time.Time) bool { return !now.Before(v.ExpiresAt()) }

// Priority returns the header priority, mapping UNSPECIFIED to NORMAL.
func (v *Verified) Priority() dtnpb.Priority {
	if p := v.Header.GetPriority(); p != dtnpb.Priority_PRIORITY_UNSPECIFIED {
		return p
	}
	return dtnpb.Priority_PRIORITY_NORMAL
}

// Verify checks everything a relay can check without the destination's key.
// It does not check expiry; call Expired with the local clock.
func Verify(b *dtnpb.Bundle) (*Verified, error) {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
	}
	if n := len(b.GetHeader()); n == 0 || n > wire.MaxHeaderSize {
		return nil, bad("header is %d bytes", n)
	}
	if n := len(b.GetEncapsulatedKey()); n != wire.EncapsulatedKeySize {
		return nil, bad("encapsulated key is %d bytes", n)
	}
	if n := len(b.GetCiphertext()); n < wire.AEADOverhead || n > wire.MaxPlaintextSize+wire.AEADOverhead {
		return nil, bad("ciphertext is %d bytes", n)
	}
	if n := len(b.GetSignature()); n != wire.SignatureSize {
		return nil, bad("signature is %d bytes", n)
	}

	h := &dtnpb.BundleHeader{}
	if err := proto.Unmarshal(b.GetHeader(), h); err != nil {
		return nil, bad("header: %v", err)
	}
	if len(h.GetSource()) != wire.IDSize || len(h.GetDestination()) != wire.IDSize {
		return nil, bad("source/destination IDs must be %d bytes", wire.IDSize)
	}
	if h.GetLifetimeS() == 0 {
		return nil, bad("zero lifetime")
	}
	if h.GetCreatedUnixMs() > MaxCreatedMs {
		return nil, bad("creation time out of range")
	}
	if !validPriority(h.GetPriority()) {
		return nil, bad("unknown priority %d", h.GetPriority())
	}
	src, err := identity.ContactFromKeys(h.GetSourceSigningKey(), h.GetSourceKemKey())
	if err != nil {
		return nil, bad("source keys: %v", err)
	}
	if !bytes.Equal(src.NodeID(), h.GetSource()) {
		return nil, bad("source ID does not match the source keys")
	}
	if !ed25519.Verify(src.SigningKey, signedMessage(b.GetHeader(), b.GetEncapsulatedKey(), b.GetCiphertext()), b.GetSignature()) {
		return nil, ErrBadSig
	}
	return &Verified{ID: wire.BundleID(b.GetHeader()), Header: h, Source: src}, nil
}

// Open decrypts a verified bundle addressed to dst.
func Open(dst *identity.Identity, b *dtnpb.Bundle, v *Verified) ([]byte, error) {
	if !bytes.Equal(v.Header.GetDestination(), dst.NodeID()) {
		return nil, ErrNotForMe
	}
	sk, err := hpke.NewDHKEMPrivateKey(dst.KEMPrivateKey())
	if err != nil {
		return nil, err
	}
	kdf, aead := suite()
	r, err := hpke.NewRecipient(b.GetEncapsulatedKey(), sk, kdf, aead, []byte(domain))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	pt, err := r.Open(b.GetHeader(), b.GetCiphertext())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	return pt, nil
}
