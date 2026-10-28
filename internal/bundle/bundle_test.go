package bundle

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/rumetla/dtnd/internal/identity"
	"github.com/rumetla/dtnd/internal/wire"
	"github.com/rumetla/dtnd/internal/wire/dtnpb"
)

var t0 = time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)

func ids(t testing.TB) (src, dst, relay *identity.Identity) {
	t.Helper()
	var all [3]*identity.Identity
	for i := range all {
		id, err := identity.Generate(nil)
		if err != nil {
			t.Fatal(err)
		}
		all[i] = id
	}
	return all[0], all[1], all[2]
}

func mustCreate(t testing.TB, src, dst *identity.Identity, payload []byte) *dtnpb.Bundle {
	t.Helper()
	b, err := Create(src, Params{
		Destination: dst.Contact(), Priority: dtnpb.Priority_PRIORITY_SOS,
		Lifetime: time.Hour, Payload: payload, Now: t0,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCreateVerifyOpen(t *testing.T) {
	src, dst, relay := ids(t)
	msg := []byte("trapped on 3rd floor, 2 people, need water")
	b := mustCreate(t, src, dst, msg)

	// A relay verifies with no keys of its own...
	v, err := Verify(b)
	if err != nil {
		t.Fatalf("relay verify: %v", err)
	}
	if !bytes.Equal(v.Header.GetSource(), src.NodeID()) || !bytes.Equal(v.Header.GetDestination(), dst.NodeID()) {
		t.Fatal("header source/destination wrong")
	}
	if v.Priority() != dtnpb.Priority_PRIORITY_SOS || !v.Created().Equal(t0) || !v.ExpiresAt().Equal(t0.Add(time.Hour)) {
		t.Fatalf("header fields wrong: %v created %v expires %v", v.Priority(), v.Created(), v.ExpiresAt())
	}
	if !bytes.Equal(v.ID, wire.BundleID(b.GetHeader())) {
		t.Fatal("verified ID differs from wire.BundleID")
	}
	// ...but cannot read the payload, and never sees it in the clear.
	if _, err := Open(relay, b, v); !errors.Is(err, ErrNotForMe) {
		t.Fatalf("relay open: got %v, want ErrNotForMe", err)
	}
	if bytes.Contains(b.GetCiphertext(), msg) {
		t.Fatal("ciphertext contains the plaintext")
	}

	got, err := Open(dst, b, v)
	if err != nil {
		t.Fatalf("destination open: %v", err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("payload %q, want %q", got, msg)
	}
}

func TestExpiry(t *testing.T) {
	src, dst, _ := ids(t)
	v, err := Verify(mustCreate(t, src, dst, []byte("x")))
	if err != nil {
		t.Fatal(err)
	}
	if v.Expired(t0.Add(59 * time.Minute)) {
		t.Fatal("expired too early")
	}
	if !v.Expired(t0.Add(time.Hour)) {
		t.Fatal("not expired at created+lifetime")
	}
}

// TestTamperingIsDetected flips one byte in each signed field.
func TestTamperingIsDetected(t *testing.T) {
	src, dst, _ := ids(t)
	orig := mustCreate(t, src, dst, []byte("hello"))
	fields := map[string]func(b *dtnpb.Bundle) []byte{
		"header":     func(b *dtnpb.Bundle) []byte { return b.Header },
		"enc":        func(b *dtnpb.Bundle) []byte { return b.EncapsulatedKey },
		"ciphertext": func(b *dtnpb.Bundle) []byte { return b.Ciphertext },
		"signature":  func(b *dtnpb.Bundle) []byte { return b.Signature },
	}
	for name, field := range fields {
		for _, i := range []int{0, len(field(orig)) / 2, len(field(orig)) - 1} {
			b := proto.Clone(orig).(*dtnpb.Bundle)
			field(b)[i] ^= 0x01
			if _, err := Verify(b); err == nil {
				t.Errorf("%s byte %d flipped: Verify accepted it", name, i)
			}
		}
	}
}

// TestMutableFieldsAreNotSigned: relays change hop count and copies.
func TestMutableFieldsAreNotSigned(t *testing.T) {
	src, dst, _ := ids(t)
	b := mustCreate(t, src, dst, []byte("hello"))
	b.HopCount, b.CopiesLeft = 7, 3
	if _, err := Verify(b); err != nil {
		t.Fatalf("changing hop count broke verification: %v", err)
	}
}

// TestSignedMessageIsUnambiguous: moving a byte from one field into its
// neighbour must change the signed message (the reason for the length prefixes).
func TestSignedMessageIsUnambiguous(t *testing.T) {
	h, e, c := []byte("HEADER"), []byte("ENCAPKEY"), []byte("CIPHER")
	shifted := signedMessage(append(bytes.Clone(h), e[0]), append(bytes.Clone(e[1:]), c[0]), c[1:])
	if bytes.Equal(signedMessage(h, e, c), shifted) {
		t.Fatal("shifting bytes across field boundaries left the signed message unchanged")
	}
}

func TestForgedSourceIsRejected(t *testing.T) {
	src, dst, attacker := ids(t)
	b := mustCreate(t, src, dst, []byte("hello"))
	h := &dtnpb.BundleHeader{}
	if err := proto.Unmarshal(b.Header, h); err != nil {
		t.Fatal(err)
	}
	// The attacker keeps the victim's source ID but swaps in their own keys
	// and re-signs: the ID no longer matches the keys.
	ac := attacker.Contact()
	h.SourceSigningKey, h.SourceKemKey = ac.SigningKey, ac.KEMKey.Bytes()
	b.Header, _ = proto.Marshal(h)
	b.Signature = attacker.Sign(signedMessage(b.Header, b.EncapsulatedKey, b.Ciphertext))
	if _, err := Verify(b); !errors.Is(err, ErrInvalid) {
		t.Fatalf("forged source: got %v, want ErrInvalid", err)
	}
}

func TestCreateRejects(t *testing.T) {
	src, dst, _ := ids(t)
	base := Params{Destination: dst.Contact(), Lifetime: time.Hour, Now: t0, Priority: dtnpb.Priority_PRIORITY_NORMAL}
	cases := map[string]struct {
		mut  func(*Params)
		want error
	}{
		"payload too large": {func(p *Params) { p.Payload = make([]byte, wire.MaxPlaintextSize+1) }, ErrTooLarge},
		"zero lifetime":     {func(p *Params) { p.Lifetime = 0 }, ErrBadLifetime},
		"sub-second":        {func(p *Params) { p.Lifetime = 500 * time.Millisecond }, ErrBadLifetime},
		"bad priority":      {func(p *Params) { p.Priority = 99 }, ErrInvalid},
		"before 1970":       {func(p *Params) { p.Now = time.Unix(-10, 0) }, ErrInvalid},
	}
	for name, c := range cases {
		p := base
		c.mut(&p)
		if _, err := Create(src, p); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
}

// TestMaxBundleFitsInFrame repeats the wire budget test with real crypto output.
func TestMaxBundleFitsInFrame(t *testing.T) {
	src, dst, _ := ids(t)
	b := mustCreate(t, src, dst, make([]byte, wire.MaxPlaintextSize))
	frame, err := wire.Encode(&dtnpb.Frame{Sender: src.NodeID(), Body: &dtnpb.Frame_Bundle{Bundle: b}})
	if err != nil {
		t.Fatalf("largest bundle does not fit in a frame: %v", err)
	}
	t.Logf("frame with %d-byte payload: %d bytes (limit %d)", wire.MaxPlaintextSize, len(frame), wire.MaxFrameSize)
}

func FuzzVerify(f *testing.F) {
	src, dst, _ := ids(f)
	good, _ := proto.Marshal(mustCreate(f, src, dst, []byte("seed")))
	f.Add(good)
	f.Fuzz(func(t *testing.T, raw []byte) {
		b := &dtnpb.Bundle{}
		if proto.Unmarshal(raw, b) != nil {
			return
		}
		_, _ = Verify(b) // must never panic
	})
}

func BenchmarkCreate(b *testing.B) {
	src, dst, _ := ids(b)
	payload := make([]byte, 200)
	for b.Loop() {
		mustCreate(b, src, dst, payload)
	}
}

func BenchmarkVerify(b *testing.B) {
	src, dst, _ := ids(b)
	bun := mustCreate(b, src, dst, make([]byte, 200))
	for b.Loop() {
		if _, err := Verify(bun); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOpen(b *testing.B) {
	src, dst, _ := ids(b)
	bun := mustCreate(b, src, dst, make([]byte, 200))
	v, _ := Verify(bun)
	for b.Loop() {
		if _, err := Open(dst, bun, v); err != nil {
			b.Fatal(err)
		}
	}
}
