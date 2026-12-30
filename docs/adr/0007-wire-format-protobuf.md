# 0007. Protocol Buffers wire format, signed header carried as bytes

- Status: Accepted
- Date: 2026-10-28, updated 2026-11-09

## Context

Every datagram must fit 1200 bytes (ADR 0003), and the format must evolve
over two semesters without breaking older nodes in an experiment. The brief
chose Protobuf over JSON. The relevant standard, BPv7, uses CBOR.

## Decision

- All frames are Protobuf messages defined in `proto/dtn/v1/dtn.proto`; one
  `Frame` per datagram, with a `version` field and a `oneof` body.
- The immutable `BundleHeader` is serialized once by the source and carried
  as opaque `bytes`. Signatures and the bundle ID are computed over those exact bytes.
- Bundle ID = first 16 bytes of SHA-256(header bytes) (`wire.BundleID`). The
  header contains (source, creation time, sequence number), as BPv7 does.
- The sequence number is 64 random bits rather than a persisted counter:
  it keeps (source, creation time, sequence) unique without state, and still
  works if the clock jumps backwards (judgement; collision odds are about
  2^-64 per pair of bundles from one source in the same millisecond).
- dtnd is described as "BPv7-inspired, not interoperable".

## Evidence

**Sourced** ([Protobuf encoding guide](https://protobuf.dev/programming-guides/encoding/))

- Varints use fewer bytes for small values: field tags, ports, counts and
  priorities take one or two bytes.
- Each record's wire type tells the parser its size, which lets old parsers
  skip fields they do not know. This is how the format evolves.
- Default serialization is not deterministic, and the guide says not to
  assume serialized bytes are stable. Re-encoding a decoded header could
  therefore change the signed bytes; carrying the original bytes avoids it.
- The wire format holds field numbers, not names or types, so a reader needs
  the `.proto` file.

**Sourced** (BPv7): bundles "SHALL conform to" CBOR, and the source node ID
plus creation timestamp identify one transmission request; the timestamp
includes a sequence number
([RFC 9171, as draft 17](https://datatracker.ietf.org/doc/draft-ietf-dtn-bpbis/17/) §4, §4.1.7, §4.2.2).

**Measured**

- `TestUnknownFieldsAreSkipped`: a frame with an unknown field 99 appended
  decodes, and its known fields are unchanged.
- `TestBundleBudget`, `TestSummaryBudget`, `TestBeaconSize`: worst-case sizes
  134 B (header), 106 B (beacon), 909 B plaintext per bundle, 64 IDs per summary.
- `FuzzDecode`: about 21,000 random inputs in 20 s, no panic; CI fuzzes 30 s on every push.
- `TestIDs`: changing any header byte changes the bundle ID; the ID is deterministic.

**Judgement**

- 16-byte IDs: the birthday bound is about 2^64 bundles, far beyond any
  disaster deployment, and they halve summary-vector size against 32 bytes.

## Counterarguments

1. **No interoperability with BPv7 implementations** such as `dtn7-go`,
   because RFC 9171 mandates CBOR. This is the strongest objection. Response:
   interop is out of Design 1 scope; the bundle model (IDs, lifetime, hop
   count) follows BPv7, so a CBOR codec could be added at the edge later.
2. **Not self-describing.** A packet capture is unreadable without the
   `.proto`. Response: `dtnctl` will gain a `decode` command; Wireshark can
   load `.proto` files.
3. **A code generator in the build.** `protoc` must be installed to change the
   schema. Response: generated code is committed (ADR 0008), so building
   needs only Go.
4. **Hand-written binary would be smaller.** By a few bytes per frame; we lose
   evolution rules, fuzz-safe parsing and tooling. Not worth it at 1200 bytes.
5. **Truncated IDs are not collision-resistant against an attacker** who
   generates headers on purpose (2^64 work). Response: a colliding ID only
   lets the attacker shadow their own bundle; the signature still binds each
   bundle to its source.

## Changes since acceptance

- 2026-11-09 (Phase 2): added `Summary.round` (field 4) and `Request.round`
  (field 2) so a Request names the Summary it answers (ADR 0003). New fields,
  no renumbering: a Phase 1 parser skips them, as the evolution rules intend.
- 2026-12-30 (Phase 3): added `Receipt`, `Receipts` (`Frame.body` field 15)
  and `Ack.receipt` (field 2) for delivery receipts (ADR 0011), and started
  using `Bundle.copies_left` (Spray-and-Wait, ADR 0009). A Phase 2 node drops
  a Receipts frame as an empty body and ignores `Ack.receipt`, so mixed
  versions still forward, without purging.

## Revisit when

Interoperability with an existing BPv7 network becomes a requirement.
