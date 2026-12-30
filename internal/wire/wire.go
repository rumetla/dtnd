// Package wire encodes and decodes the frames dtnd exchanges over UDP and
// enforces the size budget every frame must fit in.
//
// The protobuf schema lives in proto/dtn/v1/dtn.proto; the generated code is
// in the dtnpb subpackage. This package is the only place that should call
// proto.Marshal / proto.Unmarshal on frames, so the size and version rules
// are applied everywhere.
package wire

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

// ProtocolVersion is the Frame.version this package produces and accepts.
const ProtocolVersion = 1

// MaxFrameSize is the largest serialized Frame, in bytes.
//
// RFC 8085 §3.2: UDP applications SHOULD NOT send datagrams that exceed the
// path MTU, and the effective MTU an IPv6 path is guaranteed to carry is 1280
// bytes. 1280 - 40 (IPv6 header) - 8 (UDP header) = 1232; 1200 leaves room
// for tunnel or VPN encapsulation. See docs/adr/0003-udp-convergence-layer.md.
const MaxFrameSize = 1200

// Sizes of the fixed-length byte fields, in bytes.
const (
	IDSize                = 16 // node IDs and bundle IDs (truncated SHA-256)
	PublicKeySize         = 32 // Ed25519 and X25519 public keys
	SignatureSize         = 64 // Ed25519 signature
	EncapsulatedKeySize   = 32 // HPKE DHKEM(X25519, HKDF-SHA256) "enc"
	AEADOverhead          = 16 // ChaCha20-Poly1305 authentication tag
	StoreDigestSize       = 8
	MaxHeaderSize         = 160 // generous upper bound on a serialized BundleHeader
	MaxPlaintextSize      = 800 // application payload budget per bundle; see TestBundleBudget
	MaxIDsPerSummaryFrame = 60  // see TestSummaryBudget
	MaxReceiptsPerFrame   = 6   // see TestReceiptsBudget
)

// Errors returned by Encode and Decode. Callers match them with errors.Is.
var (
	ErrFrameTooLarge = errors.New("wire: frame exceeds MaxFrameSize")
	ErrBadVersion    = errors.New("wire: unsupported protocol version")
	ErrEmptyFrame    = errors.New("wire: frame has no body")
	ErrMalformed     = errors.New("wire: malformed frame")
)

// Encode serializes f, stamping the current ProtocolVersion, and fails with
// ErrFrameTooLarge if the result would not fit in one datagram.
func Encode(f *dtnpb.Frame) ([]byte, error) {
	if f.GetBody() == nil {
		return nil, ErrEmptyFrame
	}
	f.Version = ProtocolVersion
	b, err := proto.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("wire: marshal: %w", err)
	}
	if len(b) > MaxFrameSize {
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(b), MaxFrameSize)
	}
	return b, nil
}

// Decode parses one datagram. It rejects oversized input before parsing,
// frames from other protocol versions, and frames without a body. Unknown
// fields are skipped, which is what keeps newer senders compatible.
func Decode(b []byte) (*dtnpb.Frame, error) {
	if len(b) > MaxFrameSize {
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(b), MaxFrameSize)
	}
	f := &dtnpb.Frame{}
	if err := proto.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	if f.GetVersion() != ProtocolVersion {
		return nil, fmt.Errorf("%w: got %d, want %d", ErrBadVersion, f.GetVersion(), ProtocolVersion)
	}
	if f.GetBody() == nil {
		return nil, ErrEmptyFrame
	}
	return f, nil
}

// BundleID returns the 16-byte ID of the bundle whose serialized header is
// header. Because the header holds (source, created_unix_ms, sequence), two
// distinct transmission requests get distinct IDs; truncating SHA-256 to 128
// bits keeps the birthday bound at about 2^64 bundles.
func BundleID(header []byte) []byte {
	sum := sha256.Sum256(header)
	return sum[:IDSize]
}

// NodeID returns the 16-byte node ID for a node's Ed25519 signing key and
// X25519 KEM key. It is self-certifying: anyone holding the keys can check it.
func NodeID(signingKey, kemKey []byte) []byte {
	h := sha256.New()
	h.Write(signingKey)
	h.Write(kemKey)
	return h.Sum(nil)[:IDSize]
}
