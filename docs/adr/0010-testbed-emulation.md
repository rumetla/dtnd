# 0010. Docker testbed: silent iptables cuts, pinned IPs, netem

- Status: Accepted (Phase 0 spike, confirmed on the author's laptop)
- Date: 2026-10-28

## Context

The evaluation runs the real daemon, not a model, on 25-50 emulated nodes on
one laptop. The testbed must emulate two different things: **bad links**
(loss, delay) and **missing links** (two nodes out of range). The question
for Phase 0 was which mechanism cuts a link faithfully and restores it cleanly.

## Decision

1. One container per node on a Docker bridge network, with a **pinned IPv4
   address** per node.
2. A link between A and B is cut with **iptables INPUT DROP rules on both
   receivers** (A drops from B, B drops from A) and restored by deleting
   them. A contact schedule (Phase 4) toggles these rules.
3. Loss, delay and jitter come from **`tc netem`** on each node's egress.
4. Not used for contacts: OUTPUT DROP, and `docker network disconnect`.

## Evidence

**Measured** (`make spike` on the author's laptop, kernel 6.8.0-146-generic,
10 s phases, 20 probes/s; both runs in
[docs/spikes/2026-10-28-linkcut.md](../spikes/2026-10-28-linkcut.md))

| Cut method | Echoes during cut | Send errors seen by sender |
| --- | --- | --- |
| iptables OUTPUT DROP on sender | 16 / 200 | 185, "operation not permitted" |
| iptables INPUT DROP on both receivers | 7 / 200 | 0 |
| `docker network disconnect` | 5 / 200 | 196, "network is unreachable" |

The sandbox run gave the same pattern (0 send errors only for INPUT DROP).

The few echoes during cuts are probes from the second before the rule took
effect (1-second buckets); delivery recovered within the first second after
every restore.

- OUTPUT DROP and disconnect both **tell the sender the link is down**
  through send errors. A real radio out of range never does that, so a daemon
  could behave better in the testbed than in reality. INPUT DROP is silent,
  like real disappearance.
- Reconnecting without `--ip` changed A's address from 172.30.99.11 to
  172.30.99.2; with `--ip` it stayed 172.30.99.11. This matches the Docker
  docs, which guarantee reapplying a static IP only on container restart and
  suggest reserving addresses with `--ip-range`
  ([docker network connect](https://docs.docker.com/reference/cli/docker/network/connect/)).
- netem works on the laptop and is accurate: configured 50% loss and
  100 ms ± 20 ms delay on one leg gave 52% delivery and a 102.4 ms median RTT.
  (It failed in the build sandbox, whose kernel lacks `sch_netem`; testbed
  results must therefore come from the laptop or a stock-kernel VM.)

**Sourced**

- netem provides delay, loss (independent, 4-state Markov, Gilbert-Elliott
  burst), duplication, corruption, reordering and rate limiting
  ([tc-netem(8)](https://man7.org/linux/man-pages/man8/tc-netem.8.html)).
  Gilbert-Elliott burst loss is more realistic for radio than independent loss.
- The same man page warns that for realistic TCP results netem must sit on
  the receiver's ingress; we use UDP and apply it on each node's egress, so
  each direction is shaped once (judgement on our setup).

## Counterarguments

1. **This is emulation, not Wi-Fi.** There are no collisions, no
   basic-rate broadcast (RFC 9119), no range or fading. Response: the
   question is how the daemon behaves under intermittent, lossy contacts,
   which the testbed controls precisely. Radio realism is a stated threat to
   validity; Design 2 adds a field test on real devices.
2. **A simulator (e.g. the ONE) scales to thousands of nodes** and is the
   standard in DTN papers. Response: it runs models, not our code; the point
   of Design 1 is that the measured system is the shipped system. We cite the
   ONE's metrics so our numbers are comparable.
3. **All containers share one laptop's CPU and clock**, so timing under load
   is not independent. Response: keep message rates low, log per-node CPU, and
   check that results do not change between 25 and 50 nodes for reasons other
   than the network.
4. **iptables rules per peer grow as O(n) per node.** At 50 nodes that is at
   most 98 rules per node; fine (judgement).
5. **Every container needs NET_ADMIN.** Acceptable for a testbed image; the
   capability is not used by dtnd itself.

## Consequences

- The scenario runner (Phase 4) must assign IPs and must never rely on
  Docker keeping them across a disconnect.
- The scenario runner applies netem on the egress of each node, so a link's
  loss is the product of both directions: 50% per direction is 75% loss per
  round trip. Scenario files must state per-direction values.

## Revisit when

Phase 4 needs more than about 50 nodes, or results from one machine disagree
with a run on another.
