# ADR-009: PostgreSQL/PostGIS and retention

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

We need a relational database for the registry, missions, commands and audit. High-rate telemetry must not bloat it.

## Decision

PostgreSQL 16 + PostGIS. Telemetry is stored only as a **1 Hz downsample** in tables partitioned by day, written with batched `COPY`, and kept for 30 days by dropping partitions. Mission routes are stored as `geometry(LineString,4326)` with a GiST index. Audit is kept for 365 days. Migrations are embedded in the binary; each schema has its own `schema_migrations` table and uses an advisory lock.

## Consequences

No raw point clouds or video in Postgres. Object storage (SeaweedFS) is for Stage 11.
