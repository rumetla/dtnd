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

.PHONY: test
test: ## Run all tests with the race detector
	go test -race -count=1 ./...

.PHONY: test-cgo
test-cgo: ## Run all tests with the CGo SQLite driver (needs gcc)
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
vet: ## go vet
	go vet ./...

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

.PHONY: check
check: vet test proto-check ## What CI runs, minus lint and Docker

.PHONY: clean
clean: ## Remove build output
	rm -rf bin coverage.out
