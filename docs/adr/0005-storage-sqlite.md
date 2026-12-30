# 0005. SQLite (pure Go) for the bundle store

- Status: Accepted (Phase 1; pure-Go benchmarks still to run on the laptop)
- Date: 2026-10-28, updated 2026-10-28 after implementation

## Context

Store-and-forward means bundles must survive a daemon crash or a phone
reboot. The store must answer: "which bundle IDs do I hold?" (summary
vector), "give me bundle X", "delete everything expired", and, when full,
"which bundle do I evict?" The eviction policy (ADR 0009) is: lowest
priority first, then oldest. The brief offered SQLite or BadgerDB.

## Decision

- SQLite through `modernc.org/sqlite`, the CGo-free port, behind the
  `store.Store` interface. `-tags cgosqlite` swaps in `mattn/go-sqlite3`
  (CGo) without code changes.
- Tables `bundles` (indexed on `(priority, created_ms)` and `expires_ms`) and
  `inbox`. Bundles are stored as the serialized bytes received.
- **WAL journal with `synchronous = FULL`**, checked at open; the store
  refuses to start if either setting did not take effect.
- One database connection. Schema version in `PRAGMA user_version`; a newer
  schema is refused rather than misread.
- Eviction runs inside the insert's transaction: evict lowest-ranked bundles
  until within limits; if the new bundle is itself the lowest, roll back and
  return `ErrFull`, so nothing more important is lost for it.
- Limits default to 10,000 bundles and 64 MB (judgement, sized for a phone).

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
- Durability: in WAL mode, synchronous=FULL adds a WAL sync after each commit
  so transactions are durable across a power loss; the docs recommend NORMAL
  only "if durability is not a concern"
  ([pragma docs source](https://www.sqlite.org/docsrc/info/bcf687da9c172292)).
  With NORMAL, recent transactions "might rollback following a power failure"
  (WAL docs, quoted in [this forum thread](https://sqlite.org/forum/forumpost/3ddafd78071a64f3?raw)).
  Phones in a disaster run out of battery, so FULL.
- Badger is an LSM-tree store that separates values into a value log, based
  on the WiscKey design, and supports per-key TTL
  ([Dgraph blog](https://blog.dgraph.io/post/badger-over-rocksdb-in-dgraph/)).

**Measured** (build sandbox, CGo driver; `go test -bench . ./internal/store`)

| Operation | Time |
| --- | --- |
| Durable insert (one fsync) | 0.26 ms |
| Insert into a full 1000-bundle store (one eviction) | 0.49 ms |
| Summary vector of 1000 bundles | 0.55 ms |

All within the 1 ms budget. **The pure-Go driver has not been benchmarked
yet**: it could not be downloaded in the sandbox. Run the same command on the
laptop and record the numbers here.

- `TestEviction`: SOS replaces the oldest NORMAL; an older-than-everything
  NORMAL bundle is refused and the store is unchanged.
- `TestSurvivesSIGKILL` (cmd/dtnd): bundle, inbox and identity survive a
  SIGKILL right after the API call returned. This proves process-crash
  durability; power-loss durability rests on the SQLite documentation above
  and was not tested.

**Judgement**

- Eviction is one indexed `ORDER BY priority, created_ms LIMIT 1` in SQL; a
  key-value store would need a hand-maintained secondary index.
- Each node's `.db` file can be inspected with the `sqlite3` CLI after an experiment.
- One connection serializes all access: simple, no `SQLITE_BUSY`, and the
  per-connection `synchronous` setting cannot be lost on a second connection.
  It also means reads wait behind writes, acceptable at our rates.

## Counterarguments

1. **The transpiled SQLite is slower than C**: 1.3x-2.0x CPU time in the
   package's own measurements. Even at 2x, the sandbox numbers above stay
   near or under 1 ms. If the laptop benchmarks say otherwise, build with
   `-tags cgosqlite`.
2. **FULL costs an fsync per insert**, which is slower and wears flash. At
   our message rates (a few per second at most) the 0.26 ms cost is
   irrelevant; flash wear at that rate is negligible (judgement).
3. **Badger has native TTL.** TTL is the easy part (a periodic `DELETE`);
   priority-ordered eviction is the hard part, and SQL covers it.
4. **Android is not in modernc's supported list.** A Design 2 risk; the
   `Store` interface isolates it.
5. **A single connection limits concurrency.** Revisit if the API or
   forwarding become read-heavy; WAL allows readers alongside the writer.

## Consequences

- `go.sum` gains modernc.org/sqlite and its dependencies (pure Go) and
  mattn/go-sqlite3 (only compiled with `-tags cgosqlite`).
- CI tests both drivers.
- Schema v2 (Phase 3) adds `bundles.copies` and the `receipts` table.
  `store.Open` migrates a v1 database in one transaction, so a crash leaves
  the old schema, never a half-migrated one (`TestMigratesV1`), and refuses
  a schema newer than its own (`TestRejectsNewerSchema`).

## Revisit when

Laptop benchmarks exceed the budget, or Design 2 targets Android directly.
