# dtnd developer tasks. `make help` lists them.

MODULE   := github.com/rumetla/dtnd
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X $(MODULE)/internal/version.Version=$(VERSION)
IMAGE    ?= dtnd-node:dev
PROTOS   := $(wildcard proto/dtn/v1/*.proto)

.DEFAULT_GOAL := help

.PHONY: help
help: ## List targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  %-14s %s\n", $$1, $$2}'

.PHONY: build
build: ## Build static binaries into bin/
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/ ./cmd/... ./tools/...

# dtnd itself is pure Go, but the race detector needs cgo and therefore a
# working C compiler with libc headers, and a 64-bit Go: there is no race
# detector for linux/386. This catches both with a clear message instead of
# a page of gcc errors. (The 2026-10-28 laptop failure was a 386 Go on an
# x86_64 machine: cgo compiled with -m32 and found no 32-bit libc headers.)
.PHONY: cc-check
cc-check:
	@if [ "$$(go env GOARCH)" = 386 ] && [ "$$(uname -m)" = x86_64 ]; then \
	  echo "This Go is the 32-bit linux/386 build on an x86_64 machine: no race detector."; \
	  echo "Install the linux-amd64 archive from https://go.dev/dl/ and put it first on PATH."; \
	  echo "Without the race detector meanwhile:  make test-norace"; \
	  exit 1; fi
	@printf '#include <stdio.h>\n#include <stdint.h>\nint main(void){return 0;}\n' \
	  | $${CC:-gcc} -x c - -o /dev/null 2>/dev/null || { \
	  echo "C toolchain cannot compile a hello-world, so -race (which needs cgo) cannot work."; \
	  echo "Fix on Debian/Ubuntu/Mint:  sudo apt install --reinstall build-essential libc6-dev linux-libc-dev"; \
	  echo "Diagnose:  dpkg -L libc6-dev | grep bits/wordsize.h ; echo CC=\$$CC CPATH=\$$CPATH C_INCLUDE_PATH=\$$C_INCLUDE_PATH"; \
	  echo "Without the race detector meanwhile:  make test-norace"; \
	  exit 1; }

.PHONY: test
test: cc-check ## Run all tests with the race detector
	go test -race -count=1 ./...

.PHONY: test-norace
test-norace: ## Run all tests without cgo or the race detector
	CGO_ENABLED=0 go test -count=1 ./...

.PHONY: test-cgo
test-cgo: cc-check ## Run all tests with the CGo SQLite driver (needs gcc)
	CGO_ENABLED=1 go test -race -count=1 -tags cgosqlite ./...

.PHONY: bench
bench: ## Benchmarks for crypto and the store (record results in ADR 0005/0006)
	go test -run='^$$' -bench=. -benchtime=500x ./internal/bundle ./internal/store

.PHONY: cover
cover: ## Test with coverage; writes coverage.out and prints totals
	go test -race -count=1 -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

.PHONY: fuzz
fuzz: ## Fuzz the frame decoder for 60s
	go test -run='^$$' -fuzz=FuzzDecode -fuzztime=60s ./internal/wire

.PHONY: vet
vet: ## go vet (no C compiler needed)
	CGO_ENABLED=0 go vet ./...

.PHONY: lint
lint: ## golangci-lint (install: https://golangci-lint.run/docs/welcome/install/)
	golangci-lint run ./...

# protoc-gen-go is pinned by the `tool` directive in go.mod (Go 1.24+), so
# every machine generates byte-identical code from the same .proto.
.PHONY: proto
proto: ## Regenerate Go code from proto/
	protoc --plugin=protoc-gen-go="$$(go tool -n protoc-gen-go)" \
	  --go_out=. --go_opt=module=$(MODULE) $(PROTOS)

.PHONY: proto-check
proto-check: proto ## Fail if committed generated code is stale
	git diff --exit-code -- internal/wire/dtnpb

.PHONY: docker
docker: ## Build the node image from source
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

.PHONY: docker-prebuilt
docker-prebuilt: build ## Build the node image from bin/ (fast loop)
	docker build --target node-prebuilt -t $(IMAGE) .

.PHONY: spike
spike: ## Phase 0 link-cut spike (needs the image)
	IMAGE=$(IMAGE) test/spike/linkcut.sh

.PHONY: scenario
scenario: ## Phase 2 relay scenario: r1 -> r2 -> r3 over Docker, with and without loss (needs the image)
	IMAGE=$(IMAGE) test/scenario/relay.sh

.PHONY: check
check: vet test proto-check ## What CI runs, minus lint and Docker

.PHONY: clean
clean: ## Remove build output
	rm -rf bin coverage.out
