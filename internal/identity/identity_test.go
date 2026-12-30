package identity

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreatePersists(t *testing.T) {
	dir := t.TempDir()
	a, created, err := LoadOrCreate(dir)
	if err != nil || !created {
		t.Fatalf("first call: created=%v err=%v", created, err)
	}
	info, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key file permissions %v, want 0600", perm)
	}
	b, created, err := LoadOrCreate(dir)
	if err != nil || created {
		t.Fatalf("second call: created=%v err=%v", created, err)
	}
	if !bytes.Equal(a.NodeID(), b.NodeID()) {
		t.Fatal("reloaded identity has a different node ID")
	}
}

func TestLoadRefusesReadableKey(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := LoadOrCreate(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, KeyFile), 0o644); err != nil { //nolint:gosec // deliberately too open: the test checks it is refused
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreate(dir); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("want a permissions error, got %v", err)
	}
}

func TestLoadRejectsTruncatedKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, KeyFile), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreate(dir); err == nil {
		t.Fatal("truncated key file was accepted")
	}
}

func TestContactRoundTrip(t *testing.T) {
	id, err := Generate(nil)
	if err != nil {
		t.Fatal(err)
	}
	card := id.Contact().String()
	if !strings.HasPrefix(card, ContactPrefix) {
		t.Fatalf("card %q lacks prefix", card)
	}
	c, err := ParseContact("  " + card + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.NodeID(), id.NodeID()) {
		t.Fatal("parsed contact has a different node ID")
	}
	t.Logf("contact card is %d characters", len(card))
}

func TestParseContactRejects(t *testing.T) {
	id, _ := Generate(nil)
	card := id.Contact().String()
	// Flip one character in the key part: the checksum must catch it.
	typo := []byte(card)
	i := len(ContactPrefix) + 10
	if typo[i] == 'A' {
		typo[i] = 'B'
	} else {
		typo[i] = 'A'
	}
	cases := map[string]string{
		"no prefix":     strings.TrimPrefix(card, ContactPrefix),
		"bad base64":    ContactPrefix + "!!!",
		"too short":     card[:len(card)-5],
		"one-char typo": string(typo),
	}
	for name, s := range cases {
		if _, err := ParseContact(s); err == nil {
			t.Errorf("%s: accepted %q", name, s)
		}
	}
}

func TestDistinctIdentities(t *testing.T) {
	a, _ := Generate(nil)
	b, _ := Generate(nil)
	if bytes.Equal(a.NodeID(), b.NodeID()) {
		t.Fatal("two fresh identities share a node ID")
	}
}
