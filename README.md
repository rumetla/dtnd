# dtnd

A disruption-tolerant networking daemon in Go for disaster scenarios where
cellular and internet infrastructure is down. Nodes discover each other
without servers, store messages, carry them and forward them when they meet
(store-and-forward), with end-to-end encryption so relays cannot read what
they carry.

ITU BLG4901E Computer Engineering Design Project, Design 1 (2026-27).

**Status: Phase 1 (single-node core).** A node has a persistent identity,
creates signed and end-to-end encrypted bundles, stores them durably with
TTL expiry and priority eviction, and exposes a local API used by `dtnctl`.
Nodes do not talk to each other yet (Phase 2). See [docs/log.md](docs/log.md).

## First run (do this once)

The repository was scaffolded in a sandbox that could not reach the Go module
proxy, so `go.sum` is not committed yet. On your machine:

```sh
go mod tidy          # downloads dependencies, writes go.sum
make check           # vet + race tests + generated-code check (needs protoc)
git add go.sum && git commit -m "Add go.sum"
```

`go.mod` requires Go 1.26 ([ADR 0002](docs/adr/0002-go-1.26.md)). An older Go
(1.21+) downloads 1.26 by itself the first time you build.

For `make proto` / `make check`: `sudo apt install protobuf-compiler`.

## Quickstart

```sh
make build                                  # bin/dtnd, bin/dtnctl, bin/linkprobe
./bin/dtnd -data-dir /tmp/dtnd -log-format text &
./bin/dtnctl -data-dir /tmp/dtnd whoami     # node ID + contact card
./bin/dtnctl -data-dir /tmp/dtnd send -to self -priority sos "hello"
./bin/dtnctl -data-dir /tmp/dtnd send -to dtn1:... "for another node"   # stored for forwarding
./bin/dtnctl -data-dir /tmp/dtnd inbox
./bin/dtnctl -data-dir /tmp/dtnd store

make docker                    # node image dtnd-node:dev
docker compose -f deploy/compose.yaml up -d    # three nodes
make spike                     # link-cut spike; results/ has the table
```

## Layout

```text
cmd/dtnd/            daemon
cmd/dtnctl/          CLI client
internal/identity/   node keys, node IDs, contact cards
internal/bundle/     create (HPKE + Ed25519), verify, open
internal/store/      SQLite bundle store and inbox
internal/node/       accept/deliver/store logic, expiry sweeper
internal/api/        local HTTP API over a Unix socket, and its client
internal/wire/       frame encode/decode, size budget, IDs
internal/wire/dtnpb/ generated from proto/ (do not edit; run make proto)
internal/version/    build version
proto/dtn/v1/        wire format schema
deploy/              compose files
test/spike/          Phase 0 link-cut spike
tools/linkprobe/     probe tool used by the spike
docs/adr/            architecture decisions, with evidence and counterarguments
docs/spikes/         spike reports
```

## Design decisions

Every decision is recorded with its sources, measurements and the strongest
arguments against it: [docs/adr/](docs/adr/README.md).

## Make targets

`make help` lists them: `build`, `test`, `test-cgo`, `bench`, `cover`, `fuzz`, `vet`, `lint`,
`proto`, `proto-check`, `docker`, `docker-prebuilt`, `spike`, `check`, `clean`.
