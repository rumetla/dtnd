# dtnd

A disruption-tolerant networking daemon in Go for disaster scenarios where
cellular and internet infrastructure is down. Nodes discover each other
without servers, store messages, carry them and forward them when they meet
(store-and-forward), with end-to-end encryption so relays cannot read what
they carry.

ITU BLG4901E Computer Engineering Design Project, Design 1 (2026-27).

**Status: Phase 3 (routing and receipts).** Nodes find each other by UDP
broadcast beacons, exchange summary vectors, and forward bundles hop by hop
with per-bundle acknowledgements. Routing is Direct, Epidemic or
Spray-and-Wait (`-router`, `-copies`), with priority classes. Bundles are
signed and end-to-end encrypted, so relays carry what they cannot read, and
the destination's signed delivery receipts make relays stop carrying what
has arrived (`-receipts`). See [docs/log.md](docs/log.md).

## Requirements

- Go 1.26 or newer ([ADR 0002](docs/adr/0002-go-1.26.md)). On x86_64 use the
  **linux-amd64** archive: the linux-386 build has no race detector, so
  `make test` refuses it and explains (`make test-norace` still works).
- For `make proto` / `make proto-check`: `sudo apt install protobuf-compiler`.
- For the testbed (`make docker-prebuilt`, `make scenario`, `make spike`): Docker.

## Quickstart

```sh
make build                                  # bin/dtnd, bin/dtnctl, bin/linkprobe
./bin/dtnd -data-dir /tmp/dtnd -log-format text &
./bin/dtnctl -data-dir /tmp/dtnd whoami     # node ID + contact card
./bin/dtnctl -data-dir /tmp/dtnd send -to self -priority sos "hello"
./bin/dtnctl -data-dir /tmp/dtnd send -to dtn1:... "for another node"   # stored for forwarding
./bin/dtnctl -data-dir /tmp/dtnd inbox
./bin/dtnctl -data-dir /tmp/dtnd store      # stored bundles, copy budgets, receipts
./bin/dtnctl -data-dir /tmp/dtnd peers      # neighbours and link counters

make docker                    # node image dtnd-node:dev (or make docker-prebuilt)
docker compose -f deploy/compose.yaml up -d    # three nodes, discovering each other
make scenario                  # r1 -> r2 -> r3 relay, with and without loss
ROUTER=spray-and-wait make scenario         # same, another router
make spike                     # Phase 0 link-cut spike; results/ has the table
```

Two daemons on one machine without broadcast: give each its own port and
point the beacons at the other.

```sh
./bin/dtnd -data-dir /tmp/a -listen 127.0.0.1:50001 -beacon-to 127.0.0.1:50002 &
./bin/dtnd -data-dir /tmp/b -listen 127.0.0.1:50002 -beacon-to 127.0.0.1:50001 &
./bin/dtnctl -data-dir /tmp/a send -to "$(./bin/dtnctl -data-dir /tmp/b whoami | sed -n 's/^contact: //p')" hi
./bin/dtnctl -data-dir /tmp/b inbox
```

## Layout

```text
cmd/dtnd/            daemon
cmd/dtnctl/          CLI client
internal/identity/   node keys, node IDs, contact cards
internal/bundle/     create (HPKE + Ed25519), verify, open; delivery receipts
internal/store/      SQLite bundle store and inbox
internal/node/       accept/deliver/store logic, expiry sweeper
internal/cl/         UDP convergence layer: beacons, neighbours, summary/request, ARQ
internal/routing/    forwarding strategies (Direct, Epidemic, Spray-and-Wait)
internal/netsim/     in-memory lossy network for multi-node tests
internal/api/        local HTTP API over a Unix socket, and its client
internal/wire/       frame encode/decode, size budget, IDs
internal/wire/dtnpb/ generated from proto/ (do not edit; run make proto)
internal/version/    build version
proto/dtn/v1/        wire format schema
deploy/              compose files
test/spike/          Phase 0 link-cut spike
test/scenario/       testbed scenarios (Phase 2 relay)
tools/linkprobe/     probe tool used by the spike
docs/adr/            architecture decisions, with evidence and counterarguments
docs/spikes/         spike reports
```

## Design decisions

Every decision is recorded with its sources, measurements and the strongest
arguments against it: [docs/adr/](docs/adr/README.md).

## Make targets

`make help` lists them: `build`, `test`, `test-norace`, `test-cgo`, `bench`, `cover`, `fuzz`, `vet`, `lint`,
`proto`, `proto-check`, `docker`, `docker-prebuilt`, `spike`, `scenario`, `check`, `clean`.
