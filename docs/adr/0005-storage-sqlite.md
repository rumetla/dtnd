# 0005. SQLite (pure Go) for the bundle store

- Status: Proposed (confirmed or reversed in Phase 1)
- Date: 2026-10-28

## Context

Store-and-forward means bundles must survive a daemon crash or a phone
reboot. The store must answer: "which bundle IDs do I hold?" (summary
vector), "give me bundle X", "delete everything expired", and, when full,
"which bundle do I evict?" The eviction policy (ADR 0009) is: lowest
priority first, then oldest. The brief offered SQLite or BadgerDB.

## Decision

Use SQLite through `modernc.org/sqlite`, the CGo-free port, behind a small
`store.Store` interface so the engine can be swapped. One table of bundles
with indexed `priority`, `created`, `expires` columns; the bundle itself is
stored as the received bytes.

## Evidence

**Sourced**

- SQLite positions itself as a replacement for `fopen()` and as suited to
  devices that run without expert administration
  ([When to use SQLite](https://sqlite.org/whentouse.html)). It allows many
  readers but one writer at a time (same page); dtnd is a single process with
  one store owner, so this limit does not bite.
- `modernc.org/sqlite` is "a CGo-free port of the C SQLite3 library" and
  supports linux/amd64 and linux/arm64 among others
  ([package page](https://pkg.go.dev/modernc.org/sqlite@v1.60.1)). CGo-free
  keeps the static binaries of ADR 0002.
- Badger is an LSM-tree store that separates values into a value log, based
  on the WiscKey design, and supports per-key TTL
  ([Dgraph blog](https://blog.dgraph.io/post/badger-over-rocksdb-in-dgraph/)).

**Judgement**

- Eviction is "ORDER BY priority, created LIMIT 1", one indexed query in SQL.
  In a key-value store we would maintain a secondary index by hand and keep
  it consistent with the primary data ourselves.
- After an experiment, each node's `.db` file can be opened with the
  `sqlite3` CLI to see exactly what it held. That shortens debugging.

## Counterarguments

1. **The transpiled SQLite is slower than C.** The package's own measurements
   show 1.3x-2.0x the CPU time of native C on their queries
   ([package page](https://pkg.go.dev/modernc.org/sqlite@v1.60.1)). Response:
   a node stores hundreds to thousands of small bundles; Phase 1 benchmarks
   put/list and the budget is 1 ms per operation (judgement). `mattn/go-sqlite3`
   (CGo) is the fallback, at the cost of static builds.
2. **Badger has native TTL**, which matches bundle lifetimes directly. True,
   but TTL is the easy part (a periodic `DELETE ... WHERE expires < now`); the
   priority-ordered eviction is the hard part, and SQL covers it.
3. **Android is not in modernc's supported list** (same page). That matters
   for Design 2 on phones. Response: the `Store` interface isolates the
   engine; on Android the app layer can use the platform's own SQLite. Noted
   as a Design 2 risk.
4. **An in-memory map would be simplest.** It fails the "survive a restart"
   requirement, which is a success criterion.

## Consequences

- One new dependency in Phase 1; `go.sum` grows accordingly.
- A kill-and-restart integration test is required to call Phase 1 done.

## Revisit when

Phase 1 benchmarks exceed the budget, or Design 2 targets Android directly.
