# 0009. Direct, Epidemic and Spray-and-Wait, plus priority classes

- Status: Proposed (all three implemented, Phases 2-3; judged by Phase 5 results)
- Date: 2026-10-28, updated 2026-11-09 and 2026-12-30

## Context

The brief chose Epidemic routing. A design project needs a comparison and a
contribution, not one algorithm. Disaster traffic also has a property most
DTN traffic does not: a few messages (SOS) matter far more than the rest.

## Decision

- A `Router` interface with three implementations:
  - **Direct Delivery**: the source carries its bundle until it meets the
    destination. Lower bound on delivery, minimum overhead.
  - **Epidemic** (Vahdat & Becker): exchange summary vectors on contact, copy
    everything the peer lacks. Upper bound on delivery, maximum overhead.
  - **Binary Spray-and-Wait** (Spyropoulos et al.): the source starts with L
    copies; a node with more than one copy hands half to each new node;
    with one copy left it waits to meet the destination. L ∈ {4, 8}.
- **Priority classes** (NORMAL, HIGH, SOS) apply to every router: in a contact,
  higher priority is offered first; when the store is full, the lowest
  priority, then oldest, bundle is evicted first.
- The contribution measured in the report is the effect of priority under
  buffer and contact-time pressure.

Implementation (`internal/routing`): a `Router` answers *offer this bundle
to this neighbour?* and, for a hand-over, *how many copies go with it, how
many stay, and do we drop ours once it is acknowledged?* Direct offers only
to the destination and drops after handing over. Epidemic offers to everyone
and drops only once the destination itself has the bundle. Priority needs no
router code: the store lists bundles highest priority first, and Summaries
follow that order.

Spray-and-Wait (Phase 3, `dtnd -router spray-and-wait -copies L`, default
L = 8): the source stamps `Bundle.copies_left = L`; each node stores its
budget in `bundles.copies`. A node with n > 1 copies gives floor(n/2) to
each new neighbour and keeps the rest; with one copy it waits for the
destination. The engine applies the split to the stored budget inside one
store transaction *before* sending, so two sessions cannot both give away
the same copies, and restores it if the transfer is not acknowledged.

## Evidence

**Sourced**

- Epidemic routing: hosts exchange summary vectors on contact and request
  the messages they have not seen; a hop-count field limits spread. In the
  authors' simulations 100% of messages are eventually delivered across all
  transmission ranges, but with a 50-slot buffer delivery falls to 79.7%
  ([Vahdat & Becker, Duke University](https://cseweb.ucsd.edu/~vahdat/papers/epidemic.pdf)).
  Buffer pressure is exactly where a priority policy can matter.
- Spray-and-Wait achieves "an order of magnitude reduction in transmissions"
  against flooding; with low traffic its delay is close to flooding, and with
  high traffic or low bandwidth it beats all compared schemes on delay too.
  The same paper reports flooding's delivery falling below 50% under very
  high traffic with low bandwidth, and proves binary spraying minimizes the
  time to distribute all copies under IID mobility
  ([Spyropoulos, Psounis, Raghavendra, IEEE/ACM ToN 2008](https://www.cs.uoi.gr/~epap/L05/downloads/lt/spyropoulos-multi.pdf)).
- The summary-vector exchange is what `Summary`/`Request` frames carry; 64
  IDs fit in one frame (`TestSummaryBudget`), so stores larger than that need
  several pages (`Summary.page`, `Summary.more`).

**Measured** (Phase 2)

- `TestEpidemicRelaysAcrossAHop` / `TestDirectWaitsForTheDestination`: in a
  line a — b — c, Epidemic delivers a → c through b; Direct does not, and
  delivers only once a and c are joined.
- The same bracket in containers: `make scenario` passes with Epidemic, and
  `ROUTER=direct make scenario` fails the relay phase, as it must.
- `TestHigherPriorityGoesFirst`: an SOS bundle created after five normal ones
  arrives first.

**Measured** (Phase 3)

- `TestSprayBound` (pure logic): with L = 8, any order of binary hand-overs
  ends with exactly 8 carriers holding one copy each.
- `TestSprayAndWaitBoundsCopies` (in memory, 7 nodes all in range, the
  destination absent, L = 4): exactly 4 nodes end up carrying the bundle,
  holding 4 copies between them, and that stays so for ten more beacon
  intervals.
- `TestSprayAndWaitRelaysAcrossAHop` (in memory, L = 4, receipts off):
  delivery through the relay, after which the source still holds 2 copies,
  having sprayed half. `TestRelayOverRealUDP/spray-and-wait` does the same
  over real UDP; there the delivery receipt then clears every copy (ADR 0011).
- `ROUTER=spray-and-wait make scenario` (L = 8): with 30% netem loss, 20 of
  20 messages arrive, in 9.7-20 s over the runs, like Epidemic. That is
  expected in a three-node line, where there is only one relay to spray to.
  The spread comes from the transfer protocol (docs/log.md, 2026-12-30).

**Judgement**

- Direct Delivery and Epidemic bracket every other strategy; if a run shows
  something outside that bracket, the implementation has a bug. This is our
  built-in validation check (roadmap, Section 7).

## Counterarguments

1. **PRoPHET would fit disaster mobility better.** People move between a few
   shelters and hospitals, not randomly; encounter-history routing exploits
   that, and the reading list's Bhattacharjee et al. (2016) builds priority on
   PRoPHET. Response: PRoPHET is a stretch goal; the `Router` interface keeps
   it a drop-in. Spray-and-Wait's optimality result assumes IID mobility,
   which disaster movement is not, so we must not over-claim from it.
2. **Spray-and-Wait needs L tuned to network size**, which no node knows in a
   disaster. Response: report results for two L values and say so.
3. **Everyone will mark their messages SOS.** Priority is self-declared.
   Response: a per-source quota on SOS bundles (e.g. a few per hour) is a
   Phase 3 stretch; without it, the result shows the upper bound of the benefit.
4. **Epidemic floods the slow broadcast-rate medium.** Partly mitigated:
   bundles go by unicast after discovery (ADR 0004); only beacons are broadcast.
5. **Delivery receipts that purge copies add traffic.** They do, but they
   free buffer space network-wide. Decided in ADR 0011; Phase 5 compares runs
   with and without.
6. **Lost acks can overspend the copy budget.** If a neighbour stores a
   sprayed copy but every one of its acks is lost (6 in a row), the sender
   restores the copies it gave, and up to n/2 extra copies exist. The
   opposite choice, keeping them spent, would destroy copies on every
   transfer failure. At 30% loss the overspending case is 0.3^6 ≈ 0.07% of
   transfers; we accept it and state it.

## Consequences

- The report's main figure is delivery ratio against overhead, per router,
  per loss level, with and without priority.

## Revisit when

Phase 5 results show priority makes no measurable difference (then the
contribution shifts to PRoPHET), or routing bugs make one router unreliable.
