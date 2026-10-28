# Weekly log

Newest first. Bring this to every supervisor meeting: done, blocked, next.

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
