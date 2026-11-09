package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
)

const (
	normal int32 = 1
	high   int32 = 2
	sos    int32 = 3
)

func open(t testing.TB, l Limits) (*SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "store.db")
	s, err := Open(path, l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func meta(name string, prio int32, created time.Time) Meta {
	return Meta{ID: []byte(name), Priority: prio, Created: created, Expires: created.Add(time.Hour), Destination: []byte("dst")}
}

func put(t testing.TB, s *SQLite, m Meta) PutResult {
	t.Helper()
	r, err := s.Put(ctx, m, []byte("data:"+string(m.ID)), t0)
	if err != nil {
		t.Fatalf("put %s: %v", m.ID, err)
	}
	return r
}

func ids(t testing.TB, s *SQLite) []string {
	t.Helper()
	all, err := s.IDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(all))
	for i, id := range all {
		out[i] = string(id)
	}
	return out
}

func TestPutGetHas(t *testing.T) {
	s, _ := open(t, Limits{})
	if r := put(t, s, meta("a", normal, t0)); !r.Stored {
		t.Fatal("first put not stored")
	}
	if r := put(t, s, meta("a", normal, t0)); r.Stored {
		t.Fatal("duplicate put reported as stored")
	}
	data, err := s.Get(ctx, []byte("a"))
	if err != nil || string(data) != "data:a" {
		t.Fatalf("get: %q %v", data, err)
	}
	if _, err := s.Get(ctx, []byte("missing")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if ok, err := s.Has(ctx, []byte("a")); !ok || err != nil {
		t.Fatalf("has a: %v %v", ok, err)
	}
	if ok, _ := s.Has(ctx, []byte("b")); ok {
		t.Fatal("has b")
	}
	if err := s.Delete(ctx, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Has(ctx, []byte("a")); ok {
		t.Fatal("a survived delete")
	}
}

// TestOfferOrder: the summary vector lists SOS first, then older before newer.
func TestOfferOrder(t *testing.T) {
	s, _ := open(t, Limits{})
	put(t, s, meta("normal-new", normal, t0.Add(2*time.Minute)))
	put(t, s, meta("sos", sos, t0.Add(5*time.Minute)))
	put(t, s, meta("normal-old", normal, t0))
	put(t, s, meta("high", high, t0.Add(time.Minute)))
	want := []string{"sos", "high", "normal-old", "normal-new"}
	if got := ids(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("offer order %v, want %v", got, want)
	}
}

func TestDeleteExpired(t *testing.T) {
	s, _ := open(t, Limits{})
	m := meta("short", normal, t0)
	m.Expires = t0.Add(time.Minute)
	put(t, s, m)
	put(t, s, meta("long", normal, t0))
	if n, err := s.DeleteExpired(ctx, t0.Add(59*time.Second)); n != 0 || err != nil {
		t.Fatalf("too early: %d %v", n, err)
	}
	if n, err := s.DeleteExpired(ctx, t0.Add(time.Minute)); n != 1 || err != nil {
		t.Fatalf("at expiry: %d %v", n, err)
	}
	if got := ids(t, s); fmt.Sprint(got) != "[long]" {
		t.Fatalf("left %v", got)
	}
}

// TestEviction checks the rule from ADR 0009: when full, evict the lowest
// priority, then the oldest; refuse a bundle that would itself be evicted.
func TestEviction(t *testing.T) {
	s, _ := open(t, Limits{MaxBundles: 3})
	put(t, s, meta("normal-old", normal, t0))
	put(t, s, meta("normal-new", normal, t0.Add(time.Minute)))
	put(t, s, meta("high", high, t0))

	r := put(t, s, meta("sos", sos, t0.Add(2*time.Minute)))
	if len(r.Evicted) != 1 || string(r.Evicted[0]) != "normal-old" {
		t.Fatalf("evicted %q, want [normal-old]", r.Evicted)
	}

	// A NORMAL bundle older than everything stored ranks lowest: refused,
	// and nothing else may be evicted for it.
	before := ids(t, s)
	if _, err := s.Put(ctx, meta("normal-ancient", normal, t0.Add(-time.Hour)), []byte("x"), t0); !errors.Is(err, ErrFull) {
		t.Fatalf("got %v, want ErrFull", err)
	}
	if after := ids(t, s); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("refused put changed the store: %v -> %v", before, after)
	}

	// A newer NORMAL bundle outranks the older NORMAL one and replaces it.
	r = put(t, s, meta("normal-newest", normal, t0.Add(3*time.Minute)))
	if len(r.Evicted) != 1 || string(r.Evicted[0]) != "normal-new" {
		t.Fatalf("evicted %q, want [normal-new]", r.Evicted)
	}
	want := []string{"sos", "high", "normal-newest"}
	if got := ids(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("store %v, want %v", got, want)
	}
}

func TestByteLimit(t *testing.T) {
	s, _ := open(t, Limits{MaxBytes: 100})
	if _, err := s.Put(ctx, meta("a", normal, t0), make([]byte, 60), t0); err != nil {
		t.Fatal(err)
	}
	r, err := s.Put(ctx, meta("b", high, t0), make([]byte, 60), t0)
	if err != nil || len(r.Evicted) != 1 {
		t.Fatalf("want a evicted for b: %+v %v", r, err)
	}
	st, _ := s.Stats(ctx)
	if st.Bundles != 1 || st.Bytes != 60 {
		t.Fatalf("stats %+v", st)
	}
}

// TestSurvivesReopen: closing and reopening the file keeps bundles and inbox.
func TestSurvivesReopen(t *testing.T) {
	s, path := open(t, Limits{})
	put(t, s, meta("a", sos, t0))
	if _, err := s.Deliver(ctx, Message{ID: []byte("m"), Source: []byte("src"), Created: t0, Received: t0, Payload: []byte("hi")}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(path, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := ids(t, s2); fmt.Sprint(got) != "[a]" {
		t.Fatalf("after reopen: %v", got)
	}
	inbox, err := s2.Inbox(ctx)
	if err != nil || len(inbox) != 1 || string(inbox[0].Payload) != "hi" {
		t.Fatalf("inbox after reopen: %+v %v", inbox, err)
	}
}

func TestDeliverIsIdempotent(t *testing.T) {
	s, _ := open(t, Limits{})
	m := Message{ID: []byte("m"), Source: []byte("src"), Priority: sos, Created: t0, Received: t0, Payload: []byte("hi")}
	if fresh, err := s.Deliver(ctx, m); !fresh || err != nil {
		t.Fatalf("first: %v %v", fresh, err)
	}
	if fresh, err := s.Deliver(ctx, m); fresh || err != nil {
		t.Fatalf("second: %v %v", fresh, err)
	}
	inbox, _ := s.Inbox(ctx)
	if len(inbox) != 1 || !bytes.Equal(inbox[0].Source, []byte("src")) || !inbox[0].Created.Equal(t0) {
		t.Fatalf("inbox %+v", inbox)
	}
}

func TestStatsAndBundles(t *testing.T) {
	s, _ := open(t, Limits{})
	put(t, s, meta("a", sos, t0))
	put(t, s, meta("b", normal, t0))
	put(t, s, meta("c", normal, t0.Add(time.Second)))
	st, err := s.Stats(ctx)
	if err != nil || st.Bundles != 3 || st.ByPriority[normal] != 2 || st.ByPriority[sos] != 1 {
		t.Fatalf("stats %+v %v", st, err)
	}
	list, err := s.Bundles(ctx)
	if err != nil || len(list) != 3 || string(list[0].ID) != "a" || list[0].Size != len("data:a") || !list[0].Received.Equal(t0) {
		t.Fatalf("bundles %+v %v", list, err)
	}
}

func TestRejectsNewerSchema(t *testing.T) {
	s, path := open(t, Limits{})
	if _, err := s.db.ExecContext(ctx, "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(path, Limits{}); err == nil {
		t.Fatal("opened a database from a newer schema")
	}
}

// BenchmarkPut measures a durable insert (synchronous=FULL: one fsync per commit).
func BenchmarkPut(b *testing.B) {
	s, _ := open(b, Limits{})
	data := make([]byte, 1000)
	i := 0
	for b.Loop() {
		i++
		if _, err := s.Put(ctx, meta(fmt.Sprint(i), normal, t0), data, t0); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPutEvicting measures inserts into a full store (each evicts one).
func BenchmarkPutEvicting(b *testing.B) {
	s, _ := open(b, Limits{MaxBundles: 1000})
	data := make([]byte, 1000)
	for i := range 1000 {
		put(b, s, meta(fmt.Sprint("seed", i), normal, t0))
	}
	i := 0
	for b.Loop() {
		i++
		if _, err := s.Put(ctx, meta(fmt.Sprint(i), normal, t0.Add(time.Duration(i)*time.Second)), data, t0); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkIDs measures building the summary vector of a 1000-bundle store.
func BenchmarkIDs(b *testing.B) {
	s, _ := open(b, Limits{})
	for i := range 1000 {
		put(b, s, meta(fmt.Sprint(i), int32(i%3+1), t0.Add(time.Duration(i)*time.Second)))
	}
	for b.Loop() {
		if _, err := s.IDs(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSchemaVersionLiteralMatches(t *testing.T) {
	if setSchemaVersion != fmt.Sprintf("PRAGMA user_version = %d", schemaVersion) {
		t.Fatal("setSchemaVersion and schemaVersion disagree")
	}
}

func TestUnknown(t *testing.T) {
	s, _ := open(t, Limits{})
	put(t, s, meta("stored", normal, t0))
	if _, err := s.Deliver(ctx, Message{ID: []byte("delivered"), Source: []byte("src"), Created: t0, Received: t0, Payload: []byte("p")}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Unknown(ctx, [][]byte{[]byte("new-1"), []byte("stored"), []byte("delivered"), []byte("new-2")})
	if err != nil || fmt.Sprintf("%s", got) != "[new-1 new-2]" {
		t.Fatalf("Unknown = %s, %v", got, err)
	}
	if got, err := s.Unknown(ctx, nil); err != nil || got != nil {
		t.Fatalf("Unknown(nil) = %s, %v", got, err)
	}
}

func TestDigestTracksTheIDSet(t *testing.T) {
	a, _ := open(t, Limits{})
	b, _ := open(t, Limits{})
	digest := func(s *SQLite) []byte {
		t.Helper()
		d, err := s.Digest(ctx)
		if err != nil || len(d) != DigestSize {
			t.Fatalf("digest %x %v", d, err)
		}
		return d
	}
	empty := digest(a)
	// Same set inserted in a different order, with different priorities: same digest.
	put(t, a, meta("x", normal, t0))
	put(t, a, meta("y", sos, t0.Add(time.Second)))
	put(t, b, meta("y", normal, t0))
	put(t, b, meta("x", high, t0))
	if !bytes.Equal(digest(a), digest(b)) {
		t.Fatal("equal ID sets gave different digests")
	}
	if bytes.Equal(digest(a), empty) {
		t.Fatal("digest did not change after inserts")
	}
	if err := a.Delete(ctx, []byte("y")); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(digest(a), digest(b)) {
		t.Fatal("digest did not change after a delete")
	}
}
