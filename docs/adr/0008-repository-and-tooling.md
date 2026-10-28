# 0008. Repository layout, committed generated code, CI

- Status: Accepted
- Date: 2026-10-28

## Context

The repository is part of what is graded, and every experimental result has
to map to a commit. It must build on the author's laptop, in CI and in Docker
with as few installed tools as possible.

## Decision

1. Layout follows the Go team's guide for server projects: commands in
   `cmd/`, all logic in `internal/`. Non-Go material in `proto/`, `deploy/`,
   `test/`, `docs/`. The throwaway spike tool is in `tools/linkprobe`.
2. Generated Protobuf code is **committed**. `make proto` regenerates it;
   CI's `proto` job fails if the committed code is stale.
3. `protoc-gen-go` is pinned with a `tool` directive in go.mod, so every
   machine generates identical code.
4. CI (GitHub Actions): `go mod verify`, `go vet`, `go test -race`, a 30 s
   fuzz run, the proto check, golangci-lint v2, a Docker build, and the
   link-cut spike as a smoke test of the testbed.
5. Dependabot opens weekly update PRs for Go modules and Actions.

## Evidence

**Sourced**

- The Go guide recommends keeping server logic in `internal`, which other
  modules cannot import, and gathering commands in `cmd`
  ([Organizing a Go module](https://go.dev/doc/modules/layout)).
- `go generate` "is never run automatically by go build, go test, and so on"
  ([cmd/go](https://pkg.go.dev/cmd/go)). Without committed output, anyone
  building the repo (including the Docker build) would need `protoc`.
- Go 1.24 added `tool` directives so modules track executable dependencies
  in go.mod ([Go 1.24 release notes](https://go.dev/doc/go1.24)).
- The golangci-lint v2 config format (`version: "2"`, `linters.default`,
  exclusion presets) is from the [official docs](https://golangci-lint.run/docs/configuration/file/).

**Measured**

- `go vet`, `go test -race` and `gofmt -l` are clean on Go 1.26.8.
- The image builds and three nodes start and stop on SIGTERM with exit code 0
  (`docker compose -f deploy/compose.yaml up`, then `stop`).

## Counterarguments

1. **Committed generated code clutters diffs.** Response: it lives in one
   directory, has the standard "Code generated ... DO NOT EDIT." header that
   linters and GitHub collapse, and the proto check stops drift.
2. **`buf` is the modern Protobuf tool** (lint rules, breaking-change
   detection against `main`). Response: worth adding once the schema
   stabilizes; for one file, `protoc` is enough.
3. **The generated file records the protoc version** (3.21.12 here), so a
   different protoc version makes the proto check fail with a one-line diff.
   Response: CI uses Ubuntu 24.04's protoc, the same version; locally
   `apt install protobuf-compiler` on an Ubuntu 24.04 base gives the same.
4. **Lint was not run in the build sandbox.** No golangci-lint binary was
   reachable there. Expect the first CI run to report a few findings.
5. **Pinned Action versions go stale.** Dependabot handles that.

## Revisit when

A second schema file appears (then add `buf`), or the project gains more
than one maintainer (then add branch protection and required checks).
