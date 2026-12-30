# 0004. Discovery by periodic UDP beacons, not mDNS

- Status: Accepted (implemented in Phase 2; interval measured in Phase 4)
- Date: 2026-10-28, updated 2026-11-09 after implementation

## Context

Nodes must notice each other without a server. The brief offered mDNS or UDP
broadcast. Wi-Fi is the target medium, so the behaviour of multicast and
broadcast on IEEE 802.11 matters more than the protocol on top.

## Decision

Each node broadcasts a small `Beacon` frame (keys, unicast port, an 8-byte
digest of its store) every **3 seconds by default, with ±25% random jitter**,
on the scenario's broadcast address. A neighbour is "in contact" while its
beacons keep arriving and is dropped after 3 missed intervals. Everything
after discovery is unicast. The interval is a flag; Phase 4 measures the
trade-off.

Implementation (Phase 2): `-beacon-to` defaults to 255.255.255.255 on the
listen port, so nodes on one link need no configuration; explicit addresses
replace broadcast where it is unavailable (tests, client-isolated Wi-Fi). The
socket sets `SO_BROADCAST`, without which Linux refuses broadcast sends.
A beacon is accepted only if its sender ID is the hash of the keys it
carries. A neighbour is dropped after `PeerTimeout` = 4 intervals of
silence: about three lost beacons, still correct at the +25% jitter extreme
(3 × 1.25 < 4).

Phase 3 amendment: a Summary or bundle from an unknown node also starts a
contact, at the address the frame came from. Delivery can beat mutual
discovery when a node's first beacon predates its neighbour's socket, and
without a neighbour entry the node could not pass a delivery receipt back
(ADR 0011). Such a contact still ends after `PeerTimeout` without beacons.
Like beacons, these frames are unauthenticated, so a flood of forged ones
can create short-lived sessions; the exposure is the same as forged beacons.

The original plan said 1-2 s. The evidence below moved it to 3 s.

## Evidence

**Sourced** ([RFC 9119](https://www.rfc-editor.org/rfc/rfc9119.html),
multicast over IEEE 802 wireless):

- Multicast and broadcast frames are generally sent at the basic rate, the
  slowest rate of all connected devices (§2, §3.1.2), so they cost far more
  airtime per byte than unicast.
- They are not acknowledged, so the sender cannot retransmit (§3.1.1); a loss
  rate of 5% or more is not unusual (§3.1.1).
- With power save, every station must wake to receive them (§3.1.4): a direct
  battery cost on phones.
- mDNS in particular has caused serious degradation when many devices
  register at once (§3.2.1, §5.2).

Since mDNS is itself multicast, it inherits every one of these costs and adds
DNS record overhead. It buys us nothing we need: there are no service names
to resolve, only peers to detect.

[RFC 8085](https://www.rfc-editor.org/rfc/rfc8085.html) §3.1.3: an
application with no return traffic SHOULD NOT send more than one datagram
every 3 seconds. Beacons often have no reply, so 3 s is the compliant
default. §4.1 asks multicast users for congestion control; a fixed slow rate
with jitter is our answer.

**Measured** (`TestBeaconSize`): a worst-case Beacon frame is 106 bytes, of
which the two 32-byte public keys are 64. At one beacon per 3 s that is about
35 bytes/s per node.

**Judgement**

- Jitter avoids neighbours beaconing in lock-step and colliding every time.
- Losing one beacon only delays discovery by one interval, so unacknowledged
  delivery is acceptable for this message type and only for it.

## Counterarguments

1. **3 s is slow; short contacts may be missed.** A pedestrian passing at
   1.4 m/s through a 30 m Wi-Fi range is in contact for about 40 s
   (judgement, rough geometry), so a 3 s interval costs under 10% of it.
   Vehicles are worse. Phase 4 measures delivery against interval (1, 3, 5 s).
2. **mDNS is a standard and works with existing tools** (`avahi-browse`).
   Useful for debugging, irrelevant for function. Could be added later as an
   optional advertiser without changing the core.
3. **Broadcast does not cross routers or some AP configurations** (client
   isolation). True for infrastructure Wi-Fi. Ad-hoc / Wi-Fi Direct is Design 2;
   in Design 1 the Docker bridge carries broadcast (to verify in Phase 2, see
   below).
4. **Beacons reveal presence and keys to anyone listening.** Yes; node IDs
   are pseudonymous keys, not names. Location privacy is out of scope and
   listed as a limitation.

## Consequences

- Broadcast on the Docker bridge **verified** (2026-11-09, `make scenario`):
  with the default `-beacon-to`, each of three containers found exactly the
  neighbours its iptables rules allow (1, 2, 1). The scenario starts dtnd only
  after the cut is in place; a first version did not, and the two cut nodes
  met during startup and stayed neighbours until the timeout.
- The store digest lets two nodes skip the summary exchange when neither
  store changed, saving airtime in long contacts.

## Revisit when

Phase 4 shows that missed short contacts dominate delivery failures, or
Design 2 moves to a medium without broadcast.
