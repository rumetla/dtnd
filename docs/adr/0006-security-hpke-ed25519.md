# 0006. HPKE + Ed25519, self-certifying node IDs

- Status: Accepted (implemented early, in Phase 1; key distribution and the AEAD benchmark remain for Phase 3)
- Date: 2026-10-28, updated 2026-10-28 after implementation

## Context

Relays carry other people's messages. They must not read them, must not be
able to forge or alter them, and must still be able to route them. There is
no server, no certificate authority and no pre-shared key. The brief named
ChaCha20-Poly1305, which is a cipher; the real design problem is getting a
key to the recipient.

## Decision

- Every node has an **Ed25519** signing key and an **X25519** key.
  Node ID = first 16 bytes of SHA-256(signing key ‖ X25519 key)
  (`wire.NodeID`), so an ID can be checked against the keys without any
  directory.
- Payloads are encrypted with **HPKE** (RFC 9180) in **Base mode**, suite
  DHKEM(X25519, HKDF-SHA256) / HKDF-SHA256 / ChaCha20Poly1305, via Go's
  standard `crypto/hpke`. The serialized header is the AEAD associated data.
- The source signs `"dtnd/bundle/v1" ‖ uvarint(len(header)) ‖ header ‖
  uvarint(len(enc)) ‖ enc ‖ ciphertext` with Ed25519. Relays verify the
  signature before storing a bundle.
- Keys live in `identity.key` (0600, written atomically); the daemon refuses
  a key file others can read, as ssh does. A node's public keys are shared as a
  96-character contact card (`dtn1:` + base64url of both keys + a 4-byte checksum).
- Keys are learned from beacons, trust-on-first-use. Out-of-band
  verification (QR codes) is Design 2.

## Evidence

**Sourced**

- HPKE provides public-key encryption of arbitrary-sized plaintexts for a
  recipient public key; Base mode encrypts to the holder of a KEM private
  key; DHKEM(X25519, HKDF-SHA256) is KEM 0x0020 and ChaCha20Poly1305 is
  AEAD 0x0003 ([RFC 9180](https://ftp.nic.ad.jp/in-notes/rfc9180.txt),
  Abstract, §5.1.1, Tables 2 and 5).
- Go 1.26's `crypto/hpke` implements RFC 9180 with both of those algorithms
  ([package docs](https://pkg.go.dev/crypto/hpke@go1.26.6)). We write no
  cryptographic code, only glue.
- The standard DTN alternative, BPSec's default security contexts, uses
  AES-GCM and HMAC-SHA2 but explicitly defines no key derivation, key
  exchange or revocation, assuming key management happens elsewhere
  ([RFC 9173](https://ftp.kaist.ac.kr/rfc/rfc9173.pdf) §3.1, §4.1, §6.1). In a
  disaster there is no "elsewhere", which is why we need public-key encryption.
- Plain ChaCha20-Poly1305 has a 12-byte nonce that is "too short to be safely
  generated at random" if one key is reused more than 2^32 times
  ([x/crypto docs](https://pkg.go.dev/golang.org/x/crypto/chacha20poly1305)).
  HPKE derives a fresh key per encapsulation, so nonce reuse across bundles
  cannot happen.
- Protobuf serialization is not deterministic
  ([encoding guide](https://protobuf.dev/programming-guides/encoding/)), so
  the signature covers the header bytes as the source produced them (ADR 0007).

**Measured** (`go test ./internal/bundle`, build sandbox, 2 vCPU)

- `TestCreateVerifyOpen`: a relay verifies a bundle with no keys of its own,
  cannot open it (`ErrNotForMe`), and the plaintext does not appear in the
  ciphertext; the destination opens it.
- `TestTamperingIsDetected`: flipping a byte at the start, middle or end of
  the header, encapsulated key, ciphertext or signature makes `Verify` fail.
- `TestForgedSourceIsRejected`: keeping a victim's source ID with the
  attacker's own keys and signature is rejected (ID does not match keys).
- `TestSignedMessageIsUnambiguous`: shifting bytes across field boundaries
  changes the signed message. Without the length prefixes it would not, which
  is why they were added during implementation.
- `TestMaxBundleFitsInFrame`: an 800-byte payload with real crypto output is
  a 1071-byte frame (limit 1200).
- Per bundle: create 93 µs, verify 39 µs, open 40 µs (`-bench .`).
- Overhead: a 16-byte message became a 265-byte stored bundle; the fixed cost
  is two 32-byte source keys, a 64-byte signature, a 32-byte encapsulated key,
  a 16-byte tag and two 16-byte IDs.

## Counterarguments

1. **Cleartext headers leak metadata.** Relays see source, destination,
   time and priority: who talks to whom, and who sent an SOS. Response: they
   must, to route. Stated as a limitation; onion-style hiding is far out of scope.
2. **No forward secrecy.** In Base mode, whoever later steals a recipient's
   X25519 private key can decrypt every stored bundle sent to it. Response:
   accept for Design 1; key rotation is a Design 2 item.
3. **Trust-on-first-use can be impersonated** by an attacker who is first to
   beacon a fake key for a known person. Response: IDs are keys, not names,
   so the attacker can only claim a new ID. Binding IDs to people needs
   out-of-band verification (Design 2).
4. **AES-GCM is the DTN default and fast with AES hardware.** Both AEADs are
   in `crypto/hpke`, so this is a one-line choice. Phase 3 benchmarks both on
   the laptop and the Raspberry Pi and picks with data.
5. **Replay.** A relay can resend an old, valid bundle. Response: receivers
   deduplicate by bundle ID, and lifetime bounds how long a replay matters.
6. **Flooding with valid, signed junk.** Signatures prove origin, not good
   intent. Per-source rate limits are a stretch goal.

## Consequences

- Implemented ahead of the roadmap (Phase 3 → Phase 1) because the standard
  library made it small and a plaintext interim format would have needed a migration.
- Header gained `source_signing_key` and `source_kem_key` (64 bytes) so any
  relay can verify without a directory.
- Encryption needs the destination's X25519 key, so a node can only send to
  peers it has heard a beacon from, directly or via a relayed key. Phase 3
  defines how keys spread.

## Revisit when

A security review in Phase 3 finds a flaw, or Design 2 adds key verification
and rotation.
