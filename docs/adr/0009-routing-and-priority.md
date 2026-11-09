# 0009. Direct, Epidemic and Spray-and-Wait, plus priority classes

- Status: Proposed (Direct and Epidemic implemented in Phase 2; Spray-and-Wait in Phase 3; judged by Phase 5 results)
- Date: 2026-10-28, updated 2026-11-09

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

Implementation (Phase 2, `internal/routing`): a `Router` answers two
questions, *offer this bundle to this neighbour?* and *after it acknowledged
it, drop our copy?* Direct offers only to the destination and drops after
handing over. Epidemic offers to everyone and drops only once the
destination itself has the bundle. Priority needs no router code: the store
lists bundles highest priority first, and Summaries follow that order.
Spray-and-Wait is deferred to Phase 3 because it must rewrite the stored
copy count (`Bundle.copies_left`) on every hand-over.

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
   free buffer space network-wide; Phase 3 measures both with and without.

## Consequences

- The report's main figure is delivery ratio against overhead, per router,
  per loss level, with and without priority.

## Revisit when

Phase 5 results show priority makes no measurable difference (then the
contribution shifts to PRoPHET), or routing bugs make one router unreliable.
