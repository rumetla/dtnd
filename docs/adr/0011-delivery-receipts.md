# 0011. Signed delivery receipts that follow the bundle's carriers

- Status: Accepted (implemented in Phase 3; with and without receipts compared in Phase 5)
- Date: 2026-12-30

## Context

Epidemic routing never forgets. Once a bundle is delivered, every relay
that holds a copy keeps carrying and offering it until its lifetime ends,
and a relay that dropped its copy after handing it to the destination pulls
it in again the next time it meets a node that still carries it
(`TestReceiptsStopTheBundleTravelling`, "receipts=false"). Under buffer
pressure, those stale copies are what evicts the messages that are still
undelivered. ADR 0009 named delivery receipts as the remedy and asked for
results with and without them.

Two questions: who may declare a bundle delivered, and how far does that
news spread?

## Decision

1. **Only the destination can issue a receipt.** It signs
   `"dtnd/receipt/v1" ‖ bundle_id` with its Ed25519 key and attaches both
   of its public keys (`Receipt` in `proto/dtn/v1/dtn.proto`, 144 bytes of
   content). A relay applies a receipt only if:
   - it holds the bundle;
   - the receipt's keys hash to the destination ID in that bundle's signed
     header; and
   - the signature verifies (`bundle.VerifyReceipt`).
2. **A receipt goes only to nodes that carry the bundle**, in three ways:
   - in the destination's Ack for the bundle, which reaches the last relay;
   - back to the neighbour that handed the bundle over, as soon as a node
     purges its own copy, so the receipt retraces the delivery path during
     the same contact;
   - in a Receipts frame answering any Summary that offers a bundle the
     answering node has a receipt for (up to 6 per frame,
     `wire.MaxReceiptsPerFrame`).
3. **A node keeps every receipt it accepted or issued** (the `receipts`
   table) until the bundle would have expired. While it holds a receipt for
   a bundle, it never requests that bundle and refuses it if offered.
4. On by default; `dtnd -receipts=false` turns it off for the comparison runs.

## Evidence

**Sourced**

- Zhang, Neglia, Kurose and Towsley model three recovery schemes for
  epidemic routing, crediting them to Haas and Small: IMMUNE (a node that
  delivered keeps an "anti-packet"), IMMUNE_TX (anti-packets "propagated
  only to infected nodes") and VACCINE (to "both infected and susceptible
  nodes"). They find that IMMUNE_TX "only slightly reduces the number of
  copies sent", while VACCINE reduces it further, but "the reduction in
  buffer requirements is similar for IMMUNE TX and VACCINE"
  ([NETWORKING 2006 version](https://storm.cis.fordham.edu/~zhang/papers/Zhang05_epidemic.pdf),
  §2.3 and §2.4; journal version in Computer Networks 51(10), 2007).
- Decision 2 is IMMUNE_TX: receipts reach only nodes that hold the bundle.
  We pay for that with copies sent (the paper's result above) and save
  every receipt transmission to nodes that never had the bundle. Since
  buffer space is the resource ADR 0009's priority contribution is about,
  this trade-off favours us.
- The signature makes the receipt hard to forge. Without it, one forged
  frame could delete a real SOS from every relay. ADR 0003 counterargument 7
  already notes that control frames are not authenticated; receipts must be.

**Measured** (laptop, Go 1.26.10)

- `TestReceiptsStopTheBundleTravelling` (in-memory, a — b — c, Epidemic):
  - Without receipts, a keeps its copy, and after an a—b reconnect b pulls
    the delivered bundle again.
  - With receipts, a purges its copy in the same contact, and nothing
    travels after the reconnect.
- `TestReceiptsPurgeRelayCopies` (node level): a receipt signed by anyone
  but the destination is refused and the bundle stays; a purged bundle is
  refused when offered again.
- `TestReceipt`: rejected cases include a receipt for another bundle, a
  receipt by a non-destination, the destination's keys with someone else's
  signature, any flipped signature byte, and a bundle signature replayed as
  a receipt.
- `make scenario`, 21 bundles r1 → r2 → r3 with 30% netem loss on r2's
  egress:
  - r2, the relay, ends with 0 bundles and 21 receipts.
  - r1, the source, purged 15-16 of 21 during the contact. The rest are the
    receipt frames r2 sent back that netem dropped (about 75% got through,
    in line with 30% loss); they are purged at r1's next offer to a node
    with the receipt.
  - Before decision 2's "back to the neighbour" path existed, r1 purged
    only 1-3 of 21.
- Budget: an Ack carrying a receipt is 196 bytes; 7 receipts fit in a frame
  (`TestReceiptsBudget`).

**Judgement**

- Keeping receipts until the bundle's own expiry costs about 150 bytes per
  delivered bundle, against about 270 for the bundle itself. That is small
  enough not to need its own eviction policy in Design 1.

## Counterarguments

1. **VACCINE frees buffers faster.** Per Zhang et al., not by much in
   buffer occupancy, at the cost of sending every receipt to every node.
   Revisit if Phase 5 shows stale copies still dominate eviction.
2. **Receipts reveal who received what.** A relay learns that the
   destination got bundle X. Relays already see the destination ID in the
   header (ADR 0006), so the only new information is that delivery
   happened, and when. Stated as a limitation.
3. **Receipt frames are not acknowledged.** A lost one leaves a stale copy
   until the next offer. This is bounded, and measured above; acknowledging
   them would double the control traffic of a mechanism meant to reduce it.
4. **A destination that is offline never issues a receipt.** Then nothing
   changes compared with no receipts, which is the correct fallback.
5. **The receipt table can be flooded** with valid receipts for bundles a
   node holds. That needs one valid bundle per receipt, and the bundle is
   the bigger cost; per-source rate limits (ADR 0006 counterargument 6)
   would cover both.

## Consequences

- Wire format: `Receipt`, `Receipts` (`Frame` field 15), `Ack.receipt`
  (ADR 0007). Store schema v2 adds the `receipts` table (ADR 0005).
- Phase 5 runs every router with `-receipts` on and off.

## Revisit when

Phase 5 shows receipts make no difference to delivery under buffer
pressure (then drop them for simplicity), or that stale copies still
dominate eviction (then try VACCINE).
