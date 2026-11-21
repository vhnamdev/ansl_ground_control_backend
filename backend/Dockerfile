# syntax=docker/dockerfile:1.7
# Multi-target build:
#   docker build --target server -t orgcs/server ./backend   # all backend services
#   docker build --target edge   -t orgcs/edge   ./backend   # edge agent + simulator (+ lk CLI)

ARG GO_VERSION=1.26.11
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -ldflags "-s -w -X main.version=${VERSION}" -o /out/orgcs ./cmd/orgcs && \
    go build -ldflags "-s -w -X main.version=${VERSION}" -o /out/orgcs-edge ./cmd/orgcs-edge

FROM alpine:3.20 AS base
RUN apk add --no-cache ca-certificates tzdata wget && adduser -D -u 10001 orgcs
USER orgcs
WORKDIR /app

FROM base AS server
COPY --from=build /out/orgcs /usr/local/bin/orgcs
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --retries=6 CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["orgcs"]
CMD ["all"]

# The edge image bundles the LiveKit CLI so simulated cameras can publish a
# demo video stream (development only; see docs/runbooks/CAMERAS.md).
FROM livekit/livekit-cli:latest AS lk
# Debian (glibc) base because the lk binary is not musl-compatible.
FROM debian:bookworm-slim AS edge
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata && \
    rm -rf /var/lib/apt/lists/* && useradd -u 10001 -m orgcs
USER orgcs
WORKDIR /app
COPY --from=build /out/orgcs-edge /usr/local/bin/orgcs-edge
COPY --from=lk /lk /usr/local/bin/lk
ENTRYPOINT ["orgcs-edge"]
CMD ["sim", "--fleet", "/etc/orgcs/sim-fleet.json"]
