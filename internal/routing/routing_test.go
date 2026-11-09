package routing

import (
	"testing"

	"github.com/rumetla/dtnd/internal/store"
)

func TestRouters(t *testing.T) {
	dst, relay := []byte("destination-node"), []byte("some-relay-node!")
	e := store.Entry{Meta: store.Meta{ID: []byte("bundle"), Destination: dst}}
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
			if got := c.r.Offer(e, dst); got != c.offerDst {
				t.Errorf("Offer to destination = %v", got)
			}
			if got := c.r.Offer(e, relay); got != c.offerRelay {
				t.Errorf("Offer to relay = %v", got)
			}
			if got := c.r.Forwarded(e, dst); got != c.dropAfterDst {
				t.Errorf("drop after destination = %v", got)
			}
			if c.offerRelay {
				if got := c.r.Forwarded(e, relay); got != c.dropRelay {
					t.Errorf("drop after relay = %v", got)
				}
			}
		})
	}
}

func TestParse(t *testing.T) {
	for _, name := range Names {
		r, err := Parse(name)
		if err != nil || r.Name() != name {
			t.Errorf("Parse(%q) = %v, %v", name, r, err)
		}
	}
	if r, err := Parse("EPIDEMIC"); err != nil || r.Name() != "epidemic" {
		t.Errorf("Parse is not case-insensitive: %v %v", r, err)
	}
	if _, err := Parse("prophet"); err == nil {
		t.Error("Parse accepted an unknown router")
	}
}
