# Testbed node image: dtnd, dtnctl and linkprobe, plus iproute2 (tc/netem)
# and iptables so a scenario script can degrade or cut this node's links.
#
#   docker build -t dtnd-node:dev .                         full build inside Docker
#   make build && docker build --target node-prebuilt -t dtnd-node:dev .
#                                                           reuse binaries from bin/ (faster loop)
#
# Base images are build arguments so an offline or mirrored registry can be used.

ARG GO_IMAGE=golang:1.26-trixie
ARG RUNTIME_IMAGE=debian:trixie-slim

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
# CGO_ENABLED=0 gives static binaries that run on any Linux base image.
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X github.com/rumetla/dtnd/internal/version.Version=${VERSION}" \
      -o /out/ ./cmd/... ./tools/...

FROM ${RUNTIME_IMAGE} AS runtime-base
# Skips the install when the base image already ships the tools.
RUN if ! command -v tc >/dev/null || ! command -v iptables >/dev/null; then \
      apt-get update \
      && apt-get install -y --no-install-recommends iproute2 iptables \
      && rm -rf /var/lib/apt/lists/*; \
    fi
VOLUME /var/lib/dtnd
EXPOSE 49556/udp
CMD ["dtnd", "-data-dir", "/var/lib/dtnd"]

FROM runtime-base AS node-prebuilt
COPY bin/dtnd bin/dtnctl bin/linkprobe /usr/local/bin/

# Default target (last stage): everything built from source.
FROM runtime-base AS node
COPY --from=build /out/ /usr/local/bin/
