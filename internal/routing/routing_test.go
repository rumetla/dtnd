package routing

import (
	"testing"

	"github.com/rumetla/dtnd/internal/store"
)

var (
	dst   = []byte("destination-node")
	relay = []byte("some-relay-node!")
)

func entry(copies uint32) store.Entry {
	return store.Entry{Meta: store.Meta{ID: []byte("bundle"), Destination: dst, Copies: copies}}
}

func TestDirectAndEpidemic(t *testing.T) {
	cases := []struct {
		r                       Router
		offerDst, offerRelay    bool
		dropAfterDst, dropRelay bool
	}{
		{Direct{}, true, false, true, true},
		{Epidemic{}, true, true, true, false},
	}
	for _, c := range cases {
		t.Run(c.r.Name(), func(t *testing.T) {
			e := entry(0)
			if c.r.InitialCopies() != 0 {
				t.Error("counts copies")
			}
			if got := c.r.Offer(e, dst); got != c.offerDst {
				t.Errorf("Offer to destination = %v", got)
			}
			if got := c.r.Offer(e, relay); got != c.offerRelay {
				t.Errorf("Offer to relay = %v", got)
			}
			if got := c.r.Handover(e, dst).DropLocal; got != c.dropAfterDst {
				t.Errorf("drop after destination = %v", got)
			}
			if c.offerRelay {
				if got := c.r.Handover(e, relay).DropLocal; got != c.dropRelay {
					t.Errorf("drop after relay = %v", got)
				}
			}
		})
	}
}

func TestSprayAndWait(t *testing.T) {
	r := SprayAndWait{L: 8}
	if r.InitialCopies() != 8 {
		t.Fatal("L not used as initial budget")
	}
	// Binary spraying: 8 -> give 4 keep 4; 5 -> give 2 keep 3; 2 -> 1 and 1.
	for _, c := range []struct{ have, give, keep uint32 }{{8, 4, 4}, {5, 2, 3}, {2, 1, 1}} {
		h := r.Handover(entry(c.have), relay)
		if h.Give != c.give || h.Keep != c.keep || h.DropLocal {
			t.Errorf("hand-over of %d copies = %+v", c.have, h)
		}
		if h.Give+h.Keep != c.have {
			t.Errorf("hand-over of %d copies creates or loses copies: %+v", c.have, h)
		}
	}
	// Wait phase: one copy goes only to the destination.
	for _, have := range []uint32{1, 0} {
		if r.Offer(entry(have), relay) {
			t.Errorf("offered %d copies to a relay", have)
		}
		if !r.Offer(entry(have), dst) || !r.Handover(entry(have), dst).DropLocal {
			t.Errorf("%d copies not handed to the destination", have)
		}
	}
	if !r.Offer(entry(2), relay) {
		t.Error("2 copies not sprayed")
	}
}

// TestSprayBound: however the hand-overs fall, binary spraying never puts
// the bundle on more than L nodes.
func TestSprayBound(t *testing.T) {
	r := SprayAndWait{L: 8}
	holders := []uint32{8}
	for changed := true; changed; {
		changed = false
		for i := range holders {
			if e := entry(holders[i]); r.Offer(e, relay) {
				h := r.Handover(e, relay)
				holders[i] = h.Keep
				holders = append(holders, h.Give)
				changed = true
			}
		}
	}
	total := uint32(0)
	for _, c := range holders {
		total += c
	}
	if len(holders) != 8 || total != 8 {
		t.Fatalf("holders %v: %d nodes, %d copies; want 8 and 8", holders, len(holders), total)
	}
}

func TestParse(t *testing.T) {
	for _, name := range Names {
		r, err := Parse(name, DefaultCopies)
		if err != nil || r.Name() != name {
			t.Errorf("Parse(%q) = %v, %v", name, r, err)
		}
	}
	if r, err := Parse("EPIDEMIC", 0); err != nil || r.Name() != "epidemic" {
		t.Errorf("Parse is not case-insensitive: %v %v", r, err)
	}
	if r, _ := Parse("spray-and-wait", 4); r.InitialCopies() != 4 {
		t.Error("copies not passed to spray-and-wait")
	}
	if _, err := Parse("spray-and-wait", 1); err == nil {
		t.Error("spray-and-wait with one copy accepted")
	}
	if _, err := Parse("prophet", 8); err == nil {
		t.Error("Parse accepted an unknown router")
	}
}
