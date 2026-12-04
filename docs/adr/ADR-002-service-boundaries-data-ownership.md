# ADR-002: Service boundaries and data ownership

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

We want microservices with clear ownership without ending up with a distributed monolith.

## Decision

Six services: fleet, telemetry, mission, control, media, audit. Each one owns exactly one Postgres schema with its own role (`deploy/postgres/init`). Data used across services travels through read models on NATS: the `fleet_registry` KV bucket (fleet is the only writer) and the `AUDIT`/`ROBOT_EVENTS` streams. There are no synchronous RPCs between services on the hot path. All modules can run in one process (`orgcs all`) or in separate containers.

## Consequences

Robot permission checks in every service keep working even if fleet is down. The price is eventual consistency: an access change takes effect after a few milliseconds to a few seconds.

## Notes

When a service needs new data from another service, prefer publishing a read model over adding an RPC.
