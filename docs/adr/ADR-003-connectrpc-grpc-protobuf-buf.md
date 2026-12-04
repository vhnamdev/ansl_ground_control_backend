# ADR-003: ConnectRPC + Protobuf + Buf; no separate BFF

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

The browser needs a typed API that supports streaming, works over HTTP/1.1 and can be called with curl while debugging.

## Decision

The contracts live in `proto/` (buf lint STANDARD + FILE breaking check). The browser API uses ConnectRPC (JSON or protobuf, server streaming); the servers also accept gRPC and gRPC-Web (h2c). Live telemetry uses **Connect server streaming instead of a hand-written WebSocket**: same auth, same types, same tooling. There is no BFF service. Caddy routes `/orgcs.api.v1.<Service>/` prefixes to the owning service. Auth is a shared interceptor in every service.

## Consequences

One hop and one codebase less. The Go code is committed (`backend/gen`); TypeScript is generated into `frontend/src/gen`. Browsers cannot do bidi streaming, so setpoints go through the unary `SendSetpoint` at 10–20 Hz.

## Notes

The master plan mentions WebSocket. Connect streaming meets the same goals (real time, reconnect, typed).
