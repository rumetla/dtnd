#!/usr/bin/env bash
# Phase 2 scenario: three nodes in a line, r1 — r2 — r3, where r1 and r3
# never hear each other (iptables INPUT DROP on both ends, the silent cut the
# Phase 0 spike validated). Nodes find each other only by broadcast beacons
# on the Docker bridge (the open question of ADR 0004).
#
#   1. relay:  one SOS message r1 -> r3 must arrive through r2.
#   2. lossy:  netem loss on r2's egress; COUNT more messages r1 -> r3 must all arrive.
#
#   make docker-prebuilt && test/scenario/relay.sh     # results in results/relay-<time>/
#   ROUTER=direct test/scenario/relay.sh               # expected to FAIL phase 1: no relaying
#   LOG_LEVEL=debug test/scenario/relay.sh             # per-frame logs in results/.../r*.log
#
# Needs: docker, and root or docker-group access.
set -euo pipefail

IMAGE=${IMAGE:-dtnd-node:dev}
ROUTER=${ROUTER:-epidemic}
BEACON=${BEACON:-1s}
LOSS=${LOSS:-30%}
COUNT=${COUNT:-20}
TIMEOUT_S=${TIMEOUT_S:-60}
NET=dtn-relay
SUBNET=172.30.98.0/24
OUT=${OUT:-results/relay-$(date -u +%Y%m%dT%H%M%SZ)}
NODES=(r1 r2 r3)
declare -A IP=([r1]=172.30.98.11 [r2]=172.30.98.12 [r3]=172.30.98.13)

mkdir -p "$OUT"
SUMMARY="$OUT/summary.md"
log() { printf '[relay] %s\n' "$*" >&2; }

cleanup() {
  for n in "${NODES[@]}"; do
    docker logs "dtn-$n" >"$OUT/$n.log" 2>&1 || true
  done
  docker rm -f "${NODES[@]/#/dtn-}" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
}
trap cleanup EXIT
docker rm -f "${NODES[@]/#/dtn-}" >/dev/null 2>&1 || true
docker network rm "$NET" >/dev/null 2>&1 || true

ctl() { local n=$1; shift; docker exec "dtn-$n" dtnctl -data-dir /var/lib/dtnd "$@"; }
neighbours() { ctl "$1" peers | sed -n 's/^router [a-z-]*, \([0-9]*\) neighbours$/\1/p'; }
inbox_count() { ctl "$1" inbox | grep -c -v -e '^RECEIVED' -e '^inbox is empty' || true; }
ms_now() { date +%s%3N; }

# wait_for DESC SECONDS CMD...: poll until CMD succeeds.
wait_for() {
  local desc=$1 secs=$2; shift 2
  local deadline=$(( $(date +%s) + secs ))
  until "$@"; do
    if (( $(date +%s) >= deadline )); then
      log "TIMEOUT: $desc"
      return 1
    fi
    sleep 0.2
  done
}

docker network create --subnet "$SUBNET" "$NET" >/dev/null
# dtnd starts only once /tmp/go exists, so the cut is in place before the
# first beacon: otherwise r1 and r3 meet at startup and stay neighbours
# until the peer timeout.
for n in "${NODES[@]}"; do
  docker run -d --name "dtn-$n" --hostname "$n" --network "$NET" --ip "${IP[$n]}" --cap-add NET_ADMIN "$IMAGE" \
    sh -c 'until [ -e /tmp/go ]; do sleep 0.1; done; exec dtnd "$@"' dtnd \
    -data-dir /var/lib/dtnd -log-format text -log-level "${LOG_LEVEL:-info}" -router "$ROUTER" -beacon-interval "$BEACON" >/dev/null
done
# Silent cut between r1 and r3, on both receivers.
docker exec dtn-r1 iptables -A INPUT -s "${IP[r3]}" -j DROP
docker exec dtn-r3 iptables -A INPUT -s "${IP[r1]}" -j DROP
for n in "${NODES[@]}"; do docker exec "dtn-$n" touch /tmp/go; done

two_neighbours() { [[ "$(neighbours r2)" == 2 ]]; }
wait_for "r2 discovers r1 and r3 by broadcast" 20 two_neighbours
sleep 2 # several beacon intervals: give r1 and r3 the chance to (wrongly) meet
n1=$(neighbours r1); n3=$(neighbours r3)
log "neighbours: r1=$n1 r2=2 r3=$n3"

card=$(ctl r3 whoami | sed -n 's/^contact: //p')
result1=FAIL; t1=-
start=$(ms_now)
ctl r1 send -to "$card" -priority sos "SOS: trapped, building C" >/dev/null
one_arrived() { [[ "$(inbox_count r3)" -ge 1 ]]; }
if wait_for "SOS reaches r3 through r2" "$TIMEOUT_S" one_arrived; then
  result1=PASS; t1=$(( $(ms_now) - start ))
fi
log "phase relay: $result1 (${t1} ms)"

result2=SKIP; t2=-; got2=-
if [[ $result1 != PASS ]]; then
  :
elif ! docker exec dtn-r2 tc qdisc add dev eth0 root netem loss "$LOSS" 2>"$OUT/netem.err"; then
  log "phase lossy: SKIP (netem unavailable, see netem.err)"
else
  start=$(ms_now)
  for i in $(seq 1 "$COUNT"); do
    ctl r1 send -to "$card" "message $i" >/dev/null
  done
  all_arrived() { [[ "$(inbox_count r3)" -ge $((COUNT + 1)) ]]; }
  if wait_for "$COUNT messages through a lossy relay" "$TIMEOUT_S" all_arrived; then
    result2=PASS; t2=$(( $(ms_now) - start ))
  else
    result2=FAIL
  fi
  got2=$(( $(inbox_count r3) - 1 ))
  docker exec dtn-r2 tc qdisc del dev eth0 root || true
  log "phase lossy: $result2 ($got2/$COUNT in ${t2} ms)"
fi

for n in "${NODES[@]}"; do
  ctl "$n" peers >"$OUT/$n.peers.txt" 2>&1 || true
  ctl "$n" store >"$OUT/$n.store.txt" 2>&1 || true
done
ctl r3 inbox >"$OUT/r3.inbox.txt" 2>&1 || true

{
  echo "# Relay scenario, $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo
  echo "- image: $IMAGE; router: $ROUTER; beacon interval: $BEACON"
  echo "- topology: r1 — r2 — r3, r1/r3 cut by iptables INPUT DROP on both"
  echo "- neighbours found by broadcast: r1=$n1, r2=2, r3=$n3 (want 1, 2, 1)"
  echo "- docker: $(docker version -f '{{.Server.Version}}'); kernel: $(uname -r)"
  echo
  echo "| Phase | Result | Delivered | Time | Note |"
  echo "| --- | --- | --- | --- | --- |"
  echo "| relay | $result1 | $([[ $result1 == PASS ]] && echo 1/1 || echo 0/1) | ${t1} ms | one SOS bundle r1 -> r3 |"
  echo "| lossy | $result2 | $got2/$COUNT | ${t2} ms | netem loss $LOSS on r2 egress |"
  echo
  echo "## r2 (relay) link counters"
  echo
  echo '```text'
  cat "$OUT/r2.peers.txt"
  echo '```'
  echo
  echo "## r1 (source) link counters"
  echo
  echo '```text'
  cat "$OUT/r1.peers.txt"
  echo '```'
} >"$SUMMARY"
cat "$SUMMARY"

[[ $result1 == PASS && $result2 != FAIL && $n1 == 1 && $n3 == 1 ]]
