# ADR-007: Leases, command expiry and local safety

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

Teleoperation over a network has no real-time guarantee.

## Decision

Exclusive leases (primary key per robot, atomic upsert), TTL ≤ 60 s, renewed every ttl/3 and re-broadcast to the edge every 2 s. Commands carry `expires_at`, `ttl_ms` and a sequence number incremented atomically in the database. The edge Guard re-checks everything on a monotonic clock with a 2 s skew tolerance. A 50 Hz watchdog calls `Hold()`. STOP does not need a lease. Details: SAFETY_BOUNDARY.md.

## Consequences

The edge stays safe even if the backend is compromised. On the other hand, a robot whose clock is more than 2 s off rejects every command (fail-safe), so NTP is required.
