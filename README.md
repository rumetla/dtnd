# dtnd

A disruption-tolerant networking daemon in Go for disaster scenarios where
cellular and internet infrastructure is down. Nodes discover each other
without servers, store messages, carry them and forward them when they meet
(store-and-forward), with end-to-end encryption so relays cannot read what
they carry.

ITU BLG4901E Computer Engineering Design Project, Design 1 (2026-27).

**Status: Phase 0 (foundations).** The wire format, build, CI, container
image and testbed mechanics exist; the daemon binds its socket and shuts down
cleanly but does not route yet. See [docs/log.md](docs/log.md).

## First run (do this once)

The repository was scaffolded in a sandbox that could not reach the Go module
proxy, so `go.sum` is not committed yet. On your machine:

```sh
go mod tidy          # downloads google.golang.org/protobuf, writes go.sum
make check           # vet + race tests + generated-code check (needs protoc)
git add go.sum && git commit -m "Add go.sum"
```

`go.mod` requires Go 1.26 ([ADR 0002](docs/adr/0002-go-1.26.md)). An older Go
(1.21+) downloads 1.26 by itself the first time you build.

For `make proto` / `make check`: `sudo apt install protobuf-compiler`.

## Quickstart

```sh
make build                     # bin/dtnd, bin/dtnctl, bin/linkprobe
./bin/dtnd -listen 127.0.0.1:49556 -data-dir /tmp/dtnd -log-format text
./bin/dtnctl version

make docker                    # node image dtnd-node:dev
docker compose -f deploy/compose.yaml up -d    # three nodes
make spike                     # link-cut spike; results/ has the table
```

## Layout

```text
cmd/dtnd/            daemon
cmd/dtnctl/          CLI client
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

`make help` lists them: `build`, `test`, `cover`, `fuzz`, `vet`, `lint`,
`proto`, `proto-check`, `docker`, `docker-prebuilt`, `spike`, `check`, `clean`.
