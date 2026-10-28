#!/usr/bin/env bash
# Phase 0 spike: can a script degrade, cut and restore the link between two
# containers, and how fast does traffic recover?
#
# Node A sends 20 UDP probes/s to node B, which echoes them. The script walks
# through timed phases and records their boundaries; linkprobe then turns the
# per-second counters into a table.
#
#   make docker && test/spike/linkcut.sh            # results in results/spike-<time>/
#   PHASE_S=5 test/spike/linkcut.sh                 # shorter phases
#
# Needs: docker, and root or docker-group access. netem phases are skipped
# (and reported) if the host kernel lacks the sch_netem module.
set -euo pipefail

IMAGE=${IMAGE:-dtnd-node:dev}
PHASE_S=${PHASE_S:-10}
NET=dtn-spike
SUBNET=172.30.99.0/24
IP_A=172.30.99.11
IP_B=172.30.99.12
OUT=${OUT:-results/spike-$(date -u +%Y%m%dT%H%M%SZ)}

mkdir -p "$OUT"
PHASES="$OUT/phases.jsonl"
: >"$PHASES"

log() { printf '[spike] %s\n' "$*" >&2; }
now() { date -u +%Y-%m-%dT%H:%M:%S.%NZ; }

cleanup() {
  docker rm -f spike-a spike-b >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

# phase NAME NOTE: hold the current link state for PHASE_S seconds and record it.
phase() {
  local name=$1 note=${2:-} start end
  start=$(now)
  log "phase $name (${PHASE_S}s) $note"
  sleep "$PHASE_S"
  end=$(now)
  printf '{"name":"%s","start":"%s","end":"%s","note":"%s"}\n' "$name" "$start" "$end" "$note" >>"$PHASES"
}

ip_of_a() { docker inspect -f "{{(index .NetworkSettings.Networks \"$NET\").IPAddress}}" spike-a 2>/dev/null || echo none; }

docker network create --subnet "$SUBNET" "$NET" >/dev/null
docker run -d --name spike-b --network "$NET" --ip "$IP_B" --cap-add NET_ADMIN "$IMAGE" \
  linkprobe echo -listen :9000 >/dev/null

# Total run time covers every phase plus slack; extra seconds are ignored.
TOTAL=$((PHASE_S * 11 + 20))
docker run -d --name spike-a --network "$NET" --ip "$IP_A" --cap-add NET_ADMIN "$IMAGE" \
  linkprobe send -to "$IP_B:9000" -interval 50ms -duration "${TOTAL}s" >/dev/null
sleep 2 # let both processes start

phase baseline

# 1. Degrade: netem on A's egress (both probe and echo cross it once).
if docker exec spike-a tc qdisc add dev eth0 root netem delay 100ms 20ms loss 50% 2>"$OUT/netem.err"; then
  NETEM=yes
  phase netem "egress delay 100ms±20ms, loss 50%"
  docker exec spike-a tc qdisc del dev eth0 root
else
  NETEM=no
  log "netem unavailable: $(cat "$OUT/netem.err")"
  printf '{"name":"netem","start":"%s","end":"%s","note":"SKIPPED: %s"}\n' "$(now)" "$(now)" \
    "$(tr -d '"\n' <"$OUT/netem.err")" >>"$PHASES"
fi
phase recover-netem

# 2. Cut with iptables on the SENDER's OUTPUT chain. The interface stays up,
#    but the kernel rejects each send with EPERM, so the sender is told the
#    link is down - something a real out-of-range radio never does.
docker exec spike-a iptables -A OUTPUT -d "$IP_B" -j DROP
phase output-drop "sender OUTPUT DROP to B"
docker exec spike-a iptables -D OUTPUT -d "$IP_B" -j DROP
phase recover-output-drop

# 3. Cut with iptables on both RECEIVERS' INPUT chains. Sends succeed and the
#    packets silently vanish, like a peer walking out of radio range.
docker exec spike-b iptables -A INPUT -s "$IP_A" -j DROP
docker exec spike-a iptables -A INPUT -s "$IP_B" -j DROP
phase input-drop "both sides INPUT DROP from the peer"
docker exec spike-b iptables -D INPUT -s "$IP_A" -j DROP
docker exec spike-a iptables -D INPUT -s "$IP_B" -j DROP
phase recover-input-drop

# 4. Cut by detaching A from the network, then reattach without --ip to see
#    whether Docker keeps the address.
IP_BEFORE=$(ip_of_a)
docker network disconnect "$NET" spike-a
phase net-disconnect "docker network disconnect"
docker network connect "$NET" spike-a
IP_AFTER=$(ip_of_a)
phase recover-disconnect "reconnected without --ip: $IP_BEFORE -> $IP_AFTER"

# 5. Same, but reattach with --ip.
docker network disconnect "$NET" spike-a
docker network connect --ip "$IP_A" "$NET" spike-a
IP_PINNED=$(ip_of_a)
phase reconnect-pinned "reconnected with --ip $IP_A: got $IP_PINNED"

docker logs spike-a >"$OUT/stats.jsonl" 2>"$OUT/sender.stderr" || true
docker logs spike-b >"$OUT/echo.log" 2>&1 || true

{
  echo "# Link-cut spike, $(now)"
  echo
  echo "- image: $IMAGE; phase length: ${PHASE_S}s; probes: 20/s, 64 B"
  echo "- netem available: $NETEM"
  echo "- A's address before/after reconnect without --ip: $IP_BEFORE -> $IP_AFTER; with --ip: $IP_PINNED"
  echo "- sender-side errors by kind:"
  grep -o '"first_error":"[^"]*"' "$OUT/stats.jsonl" | sed 's/.*sendto: //; s/"$//' | sort | uniq -c | sed 's/^/    /' || true
  echo "- docker: $(docker version -f '{{.Server.Version}}' 2>/dev/null); kernel: $(uname -r)"
  echo
  docker run --rm -v "$(cd "$OUT" && pwd):/r" "$IMAGE" linkprobe summarize -stats /r/stats.jsonl -phases /r/phases.jsonl
} | tee "$OUT/summary.md"

log "results in $OUT"
