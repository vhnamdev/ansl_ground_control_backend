# ADR-004: NATS Core for live data, JetStream only for events and audit

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

Old setpoints must never be replayed. Events and audit records, on the other hand, must be durable.

## Decision

Telemetry, health, announce, lease, setpoint and command messages use **Core NATS** (at most once). The `ROBOT_EVENTS` (`robot.*.event`) and `AUDIT` (`audit.>`) streams keep 30 days, with a 2-minute dedup window on `Nats-Msg-Id`. Consumers are durable with explicit acks and idempotent handling. The registry lives in the `fleet_registry` KV bucket. The edge disables the reconnect buffer and keeps its own outbox for events.

## Consequences

A network outage loses the telemetry of that period, on purpose. Events are not lost.

## Notes

Never add a `control.*` subject to a JetStream stream.
