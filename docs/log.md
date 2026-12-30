# Weekly log

Newest first. Bring this to every supervisor meeting: done, blocked, next.

## 2026-12-30 (Phase 3: Spray-and-Wait and delivery receipts)

**Done**

- Repository on GitHub with CI running for the first time. Lint (never run
  before) found 34 issues, now fixed or annotated. Two flaky tests found on
  a 2-CPU run: one was a real shutdown bug (a clean SIGTERM sometimes exited
  with status 1), now fixed.
- Spray-and-Wait (`-router spray-and-wait -copies L`, default 8): copy
  budgets stored per bundle, split atomically before each hand-over and
  restored if it fails (ADR 0009).
- Signed delivery receipts (`-receipts`, default on): only the destination
  can issue one; they reach the relays that carry the bundle, in the Ack,
  in answer to an offer, and back along the delivery path; purged relays
  refuse the bundle afterwards (ADR 0011, new).
- New bundles are offered at once to neighbours in contact, instead of at
  their next beacon (up to 3.75 s with defaults).
- Store schema v2 with a tested migration from v1; `dtnctl store` shows copy
  budgets and receipts, `dtnctl peers` shows receipt counters.

**Changed from the plan, because of evidence**

- Receipts now also go back to the neighbour that handed over the bundle.
  Without that path, the container scenario showed the source purging only
  1-3 of 21 delivered bundles during the contact; with it, 15-16 (the rest
  were receipt frames lost to the 30% netem loss).
- The receipt design follows Zhang et al.'s IMMUNE_TX scheme rather than
  VACCINE: the paper finds similar buffer savings for both, and IMMUNE_TX
  never sends receipts to nodes that do not carry the bundle.
- The ADR's "at most one extra copy" bound for lost acks under
  Spray-and-Wait was wrong: the bound is the size of the hand-over (ADR 0009
  counterargument 6).

**Measured** (laptop)

- Containers, 1 s beacons, 30% netem loss on the relay: Epidemic and
  Spray-and-Wait always deliver 20/20, and the relay ends holding 0 bundles
  and 21 receipts. Time to deliver all 20 varies from 9.6 to 28.5 s.
  An A/B run on the Phase 2 code gave 10.1-22.6 s, so this is not a Phase 3
  regression. Debug logs show two causes in the transfer protocol (ADR 0003):
  - A lost Request costs 3-4 s, because a Summary is retried only after
    MaxRTO, at the next beacon.
  - Once acks are lost, the RTO stays backed off at up to 3 s. Karn's rule
    takes no RTT sample from retransmissions, so the RTO recovers only after
    a first-attempt ack, which is rare at 30% loss.
- In memory: Spray-and-Wait with L = 4 among 7 nodes gives exactly 4
  carriers and 4 copies, and it stays so; a new bundle reaches a neighbour
  in contact in milliseconds (the test fails at 0.5-1.1 s without the fix).

**Open**

- Decisions for the supervisor: how senders learn recipients' keys; who an
  SOS is addressed to (any rescuer?); signed control frames or a stated
  limitation; per-source SOS quota or cut.
- `make bench` on the laptop (ADR 0005); Raspberry Pi benchmark (ADR 0006)
  depends on having a Pi.
- Dependabot PRs: actions v7, SQLite drivers, protobuf 1.36 (that one needs
  `make proto`).
- Transfer speed under loss (above). Candidate fixes:
  - Echo a per-transmission number in the Ack, so every ack gives an RTT
    sample (the idea behind TCP timestamps, RFC 7323).
  - Retry an unanswered Summary with the same round after one RTO, instead
    of a new round after MaxRTO. Keeping the round means a late Request
    still matches, so the Phase 2 livelock cannot return.

**Next (Phase 4)**

- Scenario runner with contact schedules (ADR 0010), metrics collection
  from `/v1/peers` and `/v1/store`, the delivery-against-overhead figures.

## 2026-11-09 (Phase 2: nodes talk to each other)

**Done**

- `internal/cl`: UDP convergence layer. Broadcast beacons with jitter,
  neighbour table with timeout, Summary → Request → Bundle/Ack exchange,
  stop-and-wait transfer with RFC 6298 retransmission timeouts. Counters for
  every frame kind, for the Phase 4 overhead figures.
- `internal/routing`: `Router` interface with Direct Delivery and Epidemic
  (`dtnd -router`).
- `internal/netsim`: in-memory lossy network with broadcast and per-link
  cuts, so multi-node tests run in milliseconds without root.
- `dtnctl peers` and `GET /v1/peers`: neighbours, RTO, link counters.
- Phase 2 exit criterion met three ways: a — b — c relay in memory
  (`go test ./internal/cl`), over real UDP with three daemons
  (`TestRelayOverRealUDP`), and in containers with an iptables cut
  (`make scenario`).

**Changed from the plan, because of evidence**

- Wire format: `Summary.round` / `Request.round` added (ADR 0007), because
  without them a late Request could be matched to the wrong Summary.
- A livelock found by the lossy-link test under the race detector: Summary
  retries every 2×RTO outran a slow receiver, so every answer arrived stale.
  Fixed with a batched store lookup and a MaxRTO retry bound (ADR 0003).
- Spray-and-Wait moved to Phase 3: it has to rewrite stored copy counts,
  which the other two routers do not (ADR 0009).

**Measured** (laptop)

- Containers, 1 s beacons: SOS r1 → r3 through r2 in 0.9-1.4 s; 20 messages
  through 30% netem loss on the relay in about 8 s, none lost.
- In memory, 30% loss each way: 125 bundles, about 1 retransmission each.
- Broadcast reaches every container on the Docker bridge (ADR 0004's open item).
- `ROUTER=direct make scenario` fails to relay, as it must: Direct and
  Epidemic bracket every strategy (ADR 0009).

**Resolved from the last entry**

- The laptop `make check` failure was a 32-bit (linux/386) Go on an x86_64
  machine, not broken libc headers: there is no race detector for 386, and
  cgo compiled with `-m32`. With the amd64 Go, `make test` passes with the
  race detector. `make cc-check` now detects this case.

**Open**

- `make bench` on the laptop (pure-Go SQLite numbers for ADR 0005).
- golangci-lint is not installed on the laptop; CI runs it.
- New bundles wait for the neighbour's next beacon (up to one interval)
  before they are offered. Poking sessions on store writes would cut that.

**Next (Phase 3)**

- Spray-and-Wait, delivery receipts that purge relay copies, per-source SOS
  quota (stretch), signed control frames (ADR 0003 counterargument 7).

## 2026-10-28 (Phase 1: single-node core, started ahead of schedule)

**Done**

- `internal/identity`: Ed25519 + X25519 keys in `identity.key` (0600, atomic
  write, refuses world-readable files), node IDs, 96-character contact cards
  with a checksum against typos.
- `internal/bundle`: create (HPKE + Ed25519), verify (relays, no keys
  needed), open (destination only). Tamper, forgery and field-shift tests.
- `internal/store`: SQLite, WAL + synchronous=FULL (checked at open), TTL
  sweep, priority-then-age eviction that never evicts for a lower-ranked
  bundle, inbox. Pure-Go driver by default, CGo driver with `-tags cgosqlite`.
- `internal/node` + `internal/api`: send/accept/deliver, expiry sweeper
  tested on a fake clock (`testing/synctest`), local API on a Unix socket.
- `dtnctl whoami | send | inbox | store`.
- Phase 1 exit criterion met: `TestSurvivesSIGKILL` — bundle, inbox and
  identity survive SIGKILL; a second daemon on the same directory is refused.

**Changed from the plan, because of evidence**

- Encryption and signing moved from Phase 3 to Phase 1: Go 1.26's standard
  library made it small, and it avoids a plaintext interim format (ADR 0006).
- Signature input got length prefixes after a test showed the plain
  concatenation was ambiguous (ADR 0006).
- `synchronous=FULL` instead of SQLite's WAL default, for power-loss
  durability (ADR 0005).

**Measured** (sandbox): create/verify/open 93/39/40 µs; durable insert
0.26 ms; 1000-ID summary 0.55 ms; 800-byte payload frame 1071 B.

**Laptop results (same day)**

- Link-cut spike passes every phase including netem (52% delivery, 102.4 ms
  RTT for 50% loss, 100 ms delay): ADR 0010 confirmed.
- `make check` failed before running any test: the C toolchain cannot find
  libc headers (`bits/wordsize.h`), and `-race` requires cgo. Not a code
  problem. Makefile now runs `vet` without cgo and checks the toolchain
  before race tests, printing the fix.

**Open**

- Repair libc6-dev on the laptop, then `make check` and `make bench`
  (pure-Go SQLite numbers for ADR 0005).

## Week of 2026-10-26 (Phase 0: foundations)

**Done**

- Repository skeleton: module `github.com/rumetla/dtnd`, layout per the Go
  team's guide, Makefile, CI workflow, Dependabot, golangci-lint v2 config.
- Wire format v1 (`proto/dtn/v1/dtn.proto`) with generated code and size
  budget tests: worst-case header 134 B, beacon 106 B, 909 B plaintext per
  bundle frame, 64 IDs per summary frame.
- `dtnd` skeleton: flags, JSON logging, data directory, UDP bind, clean
  SIGTERM shutdown (verified as PID 1 in a container). `dtnctl version`.
- Docker image and a three-node compose file; nodes start and stop cleanly.
- Link-cut spike: silent cuts need iptables INPUT DROP on both receivers;
  Docker reassigns addresses unless pinned (docs/spikes/2026-10-28-linkcut.md).
- ADRs 0001-0010 with sourced evidence and counterarguments.

**Changed from the original plan, because of evidence**

- Minimum Go version 1.26, not 1.24 (1.24 is out of support; 1.26 has HPKE in the standard library). ADR 0002.
- Beacon interval 3 s, not 1-2 s (RFC 8085 §3.1.3, RFC 9119). ADR 0004.
- Default port 49556, not 4556 (4556 belongs to real BPv7 nodes). ADR 0003.
- Spray-and-Wait citation is the IEEE/ACM ToN 2008 journal version.

**Blocked / open**

- netem could not be tested in the build sandbox (kernel without `sch_netem`):
  rerun `make spike` on the laptop.
- `go.sum` and the first lint run must be produced on a machine with access
  to the Go module proxy (see README, "First run").
- Supervisor questions from the roadmap doc, Section 12, still open.

**Next (Phase 1, Nov 4-17)**

- Bundle create/validate, SQLite store with TTL sweep and priority eviction,
  local API for `dtnctl send`/`inbox`, kill-and-restart test.
