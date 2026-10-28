// Package identity holds a node's long-term keys and the public "contact
// card" other nodes need to send it bundles (ADR 0006).
//
// A node has an Ed25519 key for signing and an X25519 key for receiving HPKE
// encrypted payloads. Its node ID is derived from both public keys
// (wire.NodeID), so an ID can be checked against the keys with no directory.
package identity

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rumetla/dtnd/internal/wire"
)

// KeyFile is the file inside the data directory that holds the private keys.
const KeyFile = "identity.key"

// keyFileSize: 32-byte Ed25519 seed followed by the 32-byte X25519 private key.
const keyFileSize = ed25519.SeedSize + 32

// Identity is a node's private key material.
type Identity struct {
	signing ed25519.PrivateKey
	kem     *ecdh.PrivateKey
}

// Contact is the public half of an Identity: what a sender needs.
type Contact struct {
	SigningKey ed25519.PublicKey
	KEMKey     *ecdh.PublicKey
}

// Generate creates a fresh identity from r (crypto/rand.Reader if nil).
func Generate(r io.Reader) (*Identity, error) {
	if r == nil {
		r = rand.Reader
	}
	seed := make([]byte, keyFileSize)
	if _, err := io.ReadFull(r, seed); err != nil {
		return nil, fmt.Errorf("identity: read randomness: %w", err)
	}
	return fromBytes(seed)
}

func fromBytes(b []byte) (*Identity, error) {
	if len(b) != keyFileSize {
		return nil, fmt.Errorf("identity: key material is %d bytes, want %d", len(b), keyFileSize)
	}
	kem, err := ecdh.X25519().NewPrivateKey(b[ed25519.SeedSize:])
	if err != nil {
		return nil, fmt.Errorf("identity: X25519 key: %w", err)
	}
	return &Identity{signing: ed25519.NewKeyFromSeed(b[:ed25519.SeedSize]), kem: kem}, nil
}

func (id *Identity) bytes() []byte {
	return append(bytes.Clone(id.signing.Seed()), id.kem.Bytes()...)
}

// LoadOrCreate reads dir/identity.key, or creates it if it does not exist.
// created reports whether a new identity was generated. Like ssh, it refuses
// a key file that other users can read.
func LoadOrCreate(dir string) (id *Identity, created bool, err error) {
	path := filepath.Join(dir, KeyFile)
	info, err := os.Stat(path)
	switch {
	case err == nil:
		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			return nil, false, fmt.Errorf("identity: %s has permissions %v; it must not be readable by others (chmod 600)", path, perm)
		}
		b, err := os.ReadFile(path) //nolint:gosec // path is the operator's own data directory
		if err != nil {
			return nil, false, fmt.Errorf("identity: %w", err)
		}
		id, err := fromBytes(b)
		return id, false, err
	case errors.Is(err, os.ErrNotExist):
		id, err := Generate(nil)
		if err != nil {
			return nil, false, err
		}
		if err := writeFileAtomic(path, id.bytes(), 0o600); err != nil {
			return nil, false, fmt.Errorf("identity: save: %w", err)
		}
		return id, true, nil
	default:
		return nil, false, fmt.Errorf("identity: %w", err)
	}
}

// writeFileAtomic writes to a temporary file in the same directory, syncs it
// and renames it into place, so a crash never leaves a truncated key file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Contact returns the public contact card for this identity.
func (id *Identity) Contact() Contact {
	pub, _ := id.signing.Public().(ed25519.PublicKey)
	return Contact{SigningKey: pub, KEMKey: id.kem.PublicKey()}
}

// NodeID returns this node's 16-byte ID.
func (id *Identity) NodeID() []byte { return id.Contact().NodeID() }

// Sign signs msg with the node's Ed25519 key.
func (id *Identity) Sign(msg []byte) []byte { return ed25519.Sign(id.signing, msg) }

// KEMPrivateKey returns the X25519 key used to open bundles sent to this node.
func (id *Identity) KEMPrivateKey() *ecdh.PrivateKey { return id.kem }

// NodeID returns the 16-byte node ID of the contact.
func (c Contact) NodeID() []byte { return wire.NodeID(c.SigningKey, c.KEMKey.Bytes()) }

// ContactPrefix starts every contact card string.
const ContactPrefix = "dtn1:"

const checksumSize = 4

// String encodes the contact as a copy-pasteable card:
// "dtn1:" + base64url(signing key || X25519 key || 4-byte checksum).
// The checksum catches typos when a card is typed or scanned by hand.
func (c Contact) String() string {
	raw := append(bytes.Clone([]byte(c.SigningKey)), c.KEMKey.Bytes()...)
	sum := sha256.Sum256(raw)
	raw = append(raw, sum[:checksumSize]...)
	return ContactPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// ParseContact decodes a card produced by Contact.String.
func ParseContact(s string) (Contact, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), ContactPrefix)
	if !ok {
		return Contact{}, fmt.Errorf("identity: contact must start with %q", ContactPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return Contact{}, fmt.Errorf("identity: contact is not valid base64url: %w", err)
	}
	if len(raw) != 2*wire.PublicKeySize+checksumSize {
		return Contact{}, fmt.Errorf("identity: contact is %d bytes, want %d", len(raw), 2*wire.PublicKeySize+checksumSize)
	}
	keys, check := raw[:2*wire.PublicKeySize], raw[2*wire.PublicKeySize:]
	if sum := sha256.Sum256(keys); !bytes.Equal(sum[:checksumSize], check) {
		return Contact{}, errors.New("identity: contact checksum mismatch (typo?)")
	}
	return ContactFromKeys(keys[:wire.PublicKeySize], keys[wire.PublicKeySize:])
}

// ContactFromKeys builds a contact from raw public keys, as carried in
// bundle headers and beacons.
func ContactFromKeys(signingKey, kemKey []byte) (Contact, error) {
	if len(signingKey) != ed25519.PublicKeySize {
		return Contact{}, fmt.Errorf("identity: signing key is %d bytes, want %d", len(signingKey), ed25519.PublicKeySize)
	}
	kem, err := ecdh.X25519().NewPublicKey(kemKey)
	if err != nil {
		return Contact{}, fmt.Errorf("identity: X25519 key: %w", err)
	}
	return Contact{SigningKey: ed25519.PublicKey(bytes.Clone(signingKey)), KEMKey: kem}, nil
}

// FormatID renders a node or bundle ID for logs and the CLI.
func FormatID(id []byte) string { return hex.EncodeToString(id) }
