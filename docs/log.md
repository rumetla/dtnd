# Weekly log

Newest first. Bring this to every supervisor meeting: done, blocked, next.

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
