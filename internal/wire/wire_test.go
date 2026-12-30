package wire

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

func fill(n int, b byte) []byte { return bytes.Repeat([]byte{b}, n) }

// worstCaseHeader returns a header whose every field takes its largest
// possible encoding (all varints at their maximum value).
func worstCaseHeader(t *testing.T) []byte {
	t.Helper()
	h, err := proto.Marshal(&dtnpb.BundleHeader{
		Source:           fill(IDSize, 0xAA),
		Destination:      fill(IDSize, 0xBB),
		CreatedUnixMs:    math.MaxUint64,
		Sequence:         math.MaxUint64,
		LifetimeS:        math.MaxUint32,
		Priority:         dtnpb.Priority_PRIORITY_SOS,
		SourceSigningKey: fill(PublicKeySize, 0x01),
		SourceKemKey:     fill(PublicKeySize, 0x02),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func bundleFrame(header []byte, plaintext int) *dtnpb.Frame {
	return &dtnpb.Frame{
		Sender: fill(IDSize, 0xCC),
		Body: &dtnpb.Frame_Bundle{Bundle: &dtnpb.Bundle{
			Header:          header,
			EncapsulatedKey: fill(EncapsulatedKeySize, 0x03),
			Ciphertext:      fill(plaintext+AEADOverhead, 0x04),
			Signature:       fill(SignatureSize, 0x05),
			HopCount:        math.MaxUint32,
			CopiesLeft:      math.MaxUint32,
		}},
	}
}

// TestBundleBudget proves that a bundle carrying MaxPlaintextSize bytes of
// payload fits in one frame even when every field is at its worst-case size.
// If someone grows the schema, this test fails before the network does.
func TestBundleBudget(t *testing.T) {
	h := worstCaseHeader(t)
	if len(h) > MaxHeaderSize {
		t.Fatalf("worst-case header is %d bytes, MaxHeaderSize is %d", len(h), MaxHeaderSize)
	}
	b, err := Encode(bundleFrame(h, MaxPlaintextSize))
	if err != nil {
		t.Fatalf("bundle with MaxPlaintextSize payload does not fit: %v", err)
	}

	// Report the exact headroom so the budget can be tuned with evidence.
	limit := MaxPlaintextSize
	for {
		if _, err := Encode(bundleFrame(h, limit+1)); err != nil {
			break
		}
		limit++
	}
	t.Logf("worst-case header %d B; frame at MaxPlaintextSize %d B; exact plaintext limit %d B (budget %d B)",
		len(h), len(b), limit, MaxPlaintextSize)
}

// TestSummaryBudget proves that MaxIDsPerSummaryFrame bundle IDs fit in one frame.
func TestSummaryBudget(t *testing.T) {
	summary := func(n int) *dtnpb.Frame {
		ids := make([][]byte, n)
		for i := range ids {
			ids[i] = BundleID([]byte(strconv.Itoa(i))) // distinct 16-byte IDs
		}
		return &dtnpb.Frame{
			Sender: fill(IDSize, 0xCC),
			Body:   &dtnpb.Frame_Summary{Summary: &dtnpb.Summary{Ids: ids, Page: math.MaxUint32, More: true, Round: math.MaxUint32}},
		}
	}
	if _, err := Encode(summary(MaxIDsPerSummaryFrame)); err != nil {
		t.Fatalf("%d IDs do not fit in one summary frame: %v", MaxIDsPerSummaryFrame, err)
	}
	n := MaxIDsPerSummaryFrame
	for {
		if _, err := Encode(summary(n + 1)); err != nil {
			break
		}
		n++
	}
	t.Logf("exact summary capacity %d IDs (budget %d)", n, MaxIDsPerSummaryFrame)
}

// TestBeaconSize bounds the frame broadcast every few seconds (ADR 0004):
// broadcasts go out at the slowest Wi-Fi rate, so every byte costs airtime.
func TestBeaconSize(t *testing.T) {
	b, err := Encode(&dtnpb.Frame{Sender: fill(IDSize, 1), Body: &dtnpb.Frame_Beacon{Beacon: &dtnpb.Beacon{
		SigningKey: fill(PublicKeySize, 2), KemKey: fill(PublicKeySize, 3), Port: math.MaxUint32, StoreDigest: fill(StoreDigestSize, 4),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	const maxBeacon = 128
	if len(b) > maxBeacon {
		t.Fatalf("beacon frame is %d bytes, want <= %d", len(b), maxBeacon)
	}
	t.Logf("worst-case beacon frame: %d bytes", len(b))
}

func TestRoundTrip(t *testing.T) {
	cases := map[string]*dtnpb.Frame{
		"beacon": {Sender: fill(IDSize, 1), Body: &dtnpb.Frame_Beacon{Beacon: &dtnpb.Beacon{
			SigningKey: fill(PublicKeySize, 2), KemKey: fill(PublicKeySize, 3), Port: 49556, StoreDigest: fill(StoreDigestSize, 4),
		}}},
		"summary": {Sender: fill(IDSize, 1), Body: &dtnpb.Frame_Summary{Summary: &dtnpb.Summary{Ids: [][]byte{fill(IDSize, 9)}, More: true}}},
		"request": {Sender: fill(IDSize, 1), Body: &dtnpb.Frame_Request{Request: &dtnpb.Request{Ids: [][]byte{fill(IDSize, 9)}}}},
		"ack":     {Sender: fill(IDSize, 1), Body: &dtnpb.Frame_Ack{Ack: &dtnpb.Ack{BundleId: fill(IDSize, 9)}}},
		"bundle":  bundleFrame(fill(40, 7), 100),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			b, err := Encode(in)
			if err != nil {
				t.Fatal(err)
			}
			out, err := Decode(b)
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(in, out) {
				t.Fatalf("round trip changed the frame:\n in: %v\nout: %v", in, out)
			}
		})
	}
}

func TestEncodeRejects(t *testing.T) {
	if _, err := Encode(&dtnpb.Frame{}); !errors.Is(err, ErrEmptyFrame) {
		t.Errorf("empty frame: got %v, want ErrEmptyFrame", err)
	}
	if _, err := Encode(bundleFrame(fill(40, 7), MaxFrameSize)); !errors.Is(err, ErrFrameTooLarge) {
		t.Errorf("oversized frame: got %v, want ErrFrameTooLarge", err)
	}
}

func TestDecodeRejects(t *testing.T) {
	ack := &dtnpb.Frame{Body: &dtnpb.Frame_Ack{Ack: &dtnpb.Ack{BundleId: fill(IDSize, 1)}}}

	wrongVersion := proto.Clone(ack).(*dtnpb.Frame)
	wrongVersion.Version = ProtocolVersion + 1
	b, _ := proto.Marshal(wrongVersion)
	if _, err := Decode(b); !errors.Is(err, ErrBadVersion) {
		t.Errorf("wrong version: got %v, want ErrBadVersion", err)
	}

	noBody, _ := proto.Marshal(&dtnpb.Frame{Version: ProtocolVersion})
	if _, err := Decode(noBody); !errors.Is(err, ErrEmptyFrame) {
		t.Errorf("no body: got %v, want ErrEmptyFrame", err)
	}

	if _, err := Decode(make([]byte, MaxFrameSize+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Errorf("oversized input: got %v, want ErrFrameTooLarge", err)
	}

	if _, err := Decode([]byte{0xFF, 0xFF, 0xFF}); !errors.Is(err, ErrMalformed) {
		t.Errorf("garbage: got %v, want ErrMalformed", err)
	}
}

// TestUnknownFieldsAreSkipped checks the forward-compatibility property the
// protobuf docs promise: a frame from a newer sender with a field this
// version does not know still decodes.
func TestUnknownFieldsAreSkipped(t *testing.T) {
	in := &dtnpb.Frame{Sender: fill(IDSize, 1), Body: &dtnpb.Frame_Ack{Ack: &dtnpb.Ack{BundleId: fill(IDSize, 2)}}}
	b, err := Encode(in)
	if err != nil {
		t.Fatal(err)
	}
	b = protowire.AppendTag(b, 99, protowire.VarintType)
	b = protowire.AppendVarint(b, 12345)

	out, err := Decode(b)
	if err != nil {
		t.Fatalf("frame with an unknown field was rejected: %v", err)
	}
	if !bytes.Equal(out.GetAck().GetBundleId(), in.GetAck().GetBundleId()) {
		t.Fatal("known fields changed after skipping the unknown one")
	}
}

func TestIDs(t *testing.T) {
	h1 := worstCaseHeader(t)
	h2 := append(bytes.Clone(h1), 0x00) // any change to the header bytes
	if got := len(BundleID(h1)); got != IDSize {
		t.Fatalf("BundleID length %d, want %d", got, IDSize)
	}
	if bytes.Equal(BundleID(h1), BundleID(h2)) {
		t.Fatal("different headers produced the same bundle ID")
	}
	if !bytes.Equal(BundleID(h1), BundleID(bytes.Clone(h1))) {
		t.Fatal("BundleID is not deterministic")
	}
	a := NodeID(fill(32, 1), fill(32, 2))
	b := NodeID(fill(32, 2), fill(32, 1))
	if len(a) != IDSize || bytes.Equal(a, b) {
		t.Fatal("NodeID must be 16 bytes and depend on which key is which")
	}
}

// FuzzDecode checks that no datagram, however malformed, can panic the
// decoder. Run it for longer with: go test -fuzz=FuzzDecode ./internal/wire
func FuzzDecode(f *testing.F) {
	seed, _ := Encode(&dtnpb.Frame{Body: &dtnpb.Frame_Ack{Ack: &dtnpb.Ack{BundleId: fill(IDSize, 1)}}})
	f.Add(seed)
	f.Add([]byte{})
	f.Add([]byte{0x08, 0x01})
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := Decode(b)
		if err != nil {
			return
		}
		if _, err := Encode(fr); err != nil && !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("decoded frame failed to re-encode: %v", err)
		}
	})
}

func TestReceiptsBudget(t *testing.T) {
	receipt := func(i int) *dtnpb.Receipt {
		return &dtnpb.Receipt{
			BundleId: BundleID([]byte(strconv.Itoa(i))), SigningKey: fill(PublicKeySize, 0xAA),
			KemKey: fill(PublicKeySize, 0xBB), Signature: fill(SignatureSize, 0xDD),
		}
	}
	frame := func(n int) *dtnpb.Frame {
		rs := make([]*dtnpb.Receipt, n)
		for i := range rs {
			rs[i] = receipt(i)
		}
		return &dtnpb.Frame{Sender: fill(IDSize, 0xCC), Body: &dtnpb.Frame_Receipts{Receipts: &dtnpb.Receipts{Receipts: rs}}}
	}
	if _, err := Encode(frame(MaxReceiptsPerFrame)); err != nil {
		t.Fatalf("%d receipts do not fit in one frame: %v", MaxReceiptsPerFrame, err)
	}
	n := MaxReceiptsPerFrame
	for {
		if _, err := Encode(frame(n + 1)); err != nil {
			break
		}
		n++
	}
	// An Ack carrying a receipt must fit too.
	ack := &dtnpb.Frame{Sender: fill(IDSize, 0xCC), Body: &dtnpb.Frame_Ack{Ack: &dtnpb.Ack{BundleId: fill(IDSize, 1), Receipt: receipt(0)}}}
	b, err := Encode(ack)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("exact capacity %d receipts per frame (budget %d); ack with receipt %d B", n, MaxReceiptsPerFrame, len(b))
}
