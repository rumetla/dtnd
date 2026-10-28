# 0003. UDP convergence layer, 1200-byte frames, per-bundle acks

- Status: Accepted
- Date: 2026-10-28

## Context

A convergence layer moves bundles between two nodes that are in contact. In
our scenario contacts are short and lossy (target: up to 50% packet loss),
and the network is a local one: phones and laptops in Wi-Fi range of each
other, with no internet path. The brief chose UDP over TCP, originally
because "TCP locks up when links drop". That reason is weak: in DTN,
disconnection is handled by store-and-forward above the transport, whatever
the transport is. This record replaces it with reasons that hold.

## Decision

1. Bundles travel over UDP, **one Frame per datagram**, and every Frame is at
   most **1200 bytes** (`wire.MaxFrameSize`, enforced by `wire.Encode` and
   `wire.Decode`).
2. One bundle per frame. The payload budget is 800 bytes of plaintext
   (`wire.MaxPlaintextSize`); larger messages need bundle-level fragmentation,
   which is out of Design 1 scope.
3. Reliability is ours: the receiver acks each bundle after it is stored, and
   the sender retransmits with exponential backoff. Phase 2 starts with
   **stop-and-wait** (one unacked bundle per peer at a time).
4. Default port **49556/udp**, configurable with `-listen`.

## Evidence

**Sourced**

- RFC 7122, the DTN datagram convergence layer, says UDP may be used "on a
  local network" or where the node implements congestion control; it also
  requires exactly one bundle per datagram and says large bundles should be
  fragmented at the bundle layer, not by IP
  ([RFC 7122](https://www.rfc-editor.org/rfc/rfc7122.html), Abstract, §3.2).
  Our deployment is the local-network case.
- RFC 8085 §3.2: UDP senders SHOULD NOT exceed the path MTU, and without
  path-MTU knowledge an IPv6 path is only guaranteed 1280 bytes
  ([RFC 8085](https://www.rfc-editor.org/rfc/rfc8085.html)). 1280 − 40 (IPv6) −
  8 (UDP) = 1232; 1200 leaves margin for encapsulation. RFC 8085 §1 adds that
  fragmentation lowers reliability and efficiency.
- RFC 8085 §3.3: applications that need reliable delivery MUST implement it
  themselves. Hence decision 3.
- RFC 8085 §3.1.3: low-data-volume applications SHOULD send on average no
  more than one datagram per RTT. Stop-and-wait (decision 3) meets this by
  construction, which is our congestion-control story for Design 1.
- TCPCLv4, the standard TCP convergence layer, needs a TCP connection, a
  Contact Header exchange, a TLS handshake (TLS is the RECOMMENDED policy) and
  a SESS_INIT exchange before the first bundle moves
  ([RFC 9174](https://www.rfc-editor.org/rfc/rfc9174.html) §4). Each of these
  is at least one round trip lost from a short contact, and any lost packet in
  them costs a retransmission timeout.
- The Mathis model gives TCP throughput ≈ (MSS/RTT)·C/√p and is only valid for
  light-to-moderate loss; at high loss, retransmission timeouts dominate and
  the model *over*estimates TCP
  ([Mathis et al., CCR 1997](https://courses.cs.duke.edu/fall24/compsci514/readings/mathis-tcpmodel-ccr97.pdf)).
  Our 20-50% loss scenarios sit outside the regime TCP is designed for.
- Port: 4556/udp is IANA-registered as "DTN Bundle UDP CL Protocol"
  (RFC 7122), and ports 49152-65535 "are not assigned"
  ([IANA registry](https://www.iana.org/assignments/service-names-port-numbers?search=556)).
  dtnd is not BPv7 (ADR 0007), so using 4556 would send unparseable
  datagrams to real DTN nodes.

**Measured**

- `TestBundleBudget`: a worst-case header (every varint at its maximum) is
  134 bytes, and a bundle frame fits up to 909 bytes of plaintext. The
  800-byte budget leaves 109 bytes of headroom for schema growth.
- `TestSummaryBudget`: 64 bundle IDs fit in one summary frame; the budget
  constant is 60.
- `TestPortInUse`: a busy port produces an error that names `-listen`.

**Judgement**

- Stop-and-wait throughput is one bundle per RTT: at 1 ms LAN RTT that is
  about 800 KB/s; at 100 ms emulated RTT about 8 KB/s, i.e. roughly ten
  800-byte text messages per second. Enough for text; not for photos.

## Counterarguments

1. **We are re-implementing reliability, and TCP's is battle-tested.**
   True, and the main risk of this decision. Response: our ARQ is the
   simplest possible (stop-and-wait, idempotent receive keyed by bundle ID),
   and it is exercised by integration tests under netem loss.
2. **RFC 7122 is Experimental and calls datagram CLs "discouraged in IP
   networks"** (§3.2). Response: that warning targets shared IP networks; ours
   is an isolated local network, which the same RFC allows. We state the
   restriction in the report.
3. **QUIC solves loss recovery and congestion control over UDP.** It does,
   and it is a serious option for bulk transfer. Against it for Design 1: it
   still needs a handshake per contact, brings TLS certificates into a
   system whose identities are raw public keys (ADR 0006), and adds a large
   dependency. Revisit for photos or files in Design 2.
4. **LTP (RFC 5326) is the DTN-native answer**: ARQ with "no negotiation or
   handshakes" ([RFC 5326](https://www.rfc-editor.org/rfc/rfc5326.html) §1).
   But it is Experimental, built for interplanetary delays, has no congestion
   control, and over UDP "MUST only be deployed" for development or private
   LANs (§5). Our ack scheme is effectively a tiny subset of its red-part
   delivery; we cite it as the reference design.
5. **1200 bytes is pessimistic on Ethernet/Wi-Fi (MTU 1500).** Yes; we trade
   about 20% of payload for never depending on fragmentation. RFC 8085 also
   notes that IPv4 without PMTU knowledge is only guaranteed 576 bytes; we
   accept that risk on local Wi-Fi.
6. **Port 49556 overlaps Linux's ephemeral range.** This machine's kernel
   uses 32768-60999 (`/proc/sys/net/ipv4/ip_local_port_range`), so an
   outgoing socket can briefly hold 49556 and make `bind` fail. Mitigation:
   the error names `-listen`; scenario configs set ports explicitly.

## Consequences

- No large payloads in Design 1. The `dtnctl send` limit is 800 bytes.
- The bundle budget tests fail loudly if a schema change outgrows a frame.

## Revisit when

Measured goodput in Phase 4 is too low for the scenarios, or Design 2 needs
files or photos (then: windowed ARQ, or QUIC/TCPCL as a second convergence layer).
