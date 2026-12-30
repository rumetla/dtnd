# Architecture decision records

One file per decision. Each record separates three kinds of support, because
a jury will ask which claims are proven:

- **Sourced**: stated in an RFC, official documentation or a peer-reviewed paper, linked.
- **Measured**: observed in this repository (a test or the Phase 0 spike), reproducible with the command given.
- **Judgement**: an engineering call with no source behind it. Labelled as such so it can be challenged.

Every record also lists the strongest **counterarguments** we know of, what we
do about each, and the condition under which we would reverse the decision.

| # | Decision | Status |
| --- | --- | --- |
| [0001](0001-record-decisions.md) | Record decisions as ADRs with sourced evidence | Accepted |
| [0002](0002-go-1.26.md) | Go, with 1.26 as the minimum version | Accepted |
| [0003](0003-udp-convergence-layer.md) | UDP convergence layer, 1200-byte frames, per-bundle acks | Accepted |
| [0004](0004-discovery-beacons.md) | Discovery by periodic UDP beacons, not mDNS | Accepted |
| [0005](0005-storage-sqlite.md) | SQLite (pure Go), WAL + synchronous=FULL | Accepted |
| [0006](0006-security-hpke-ed25519.md) | HPKE + Ed25519, self-certifying node IDs | Accepted |
| [0007](0007-wire-format-protobuf.md) | Protocol Buffers wire format, signed header carried as bytes | Accepted |
| [0008](0008-repository-and-tooling.md) | Repository layout, committed generated code, CI | Accepted |
| [0009](0009-routing-and-priority.md) | Direct, Epidemic and Spray-and-Wait, plus priority classes | Proposed (all implemented; judged in Phase 5) |
| [0010](0010-testbed-emulation.md) | Docker testbed: silent iptables cuts, pinned IPs, netem | Accepted |
| [0011](0011-delivery-receipts.md) | Signed delivery receipts that follow the bundle's carriers | Accepted |

"Proposed" means the decision guides the design now but is confirmed or
reversed when its phase is implemented and measured.
