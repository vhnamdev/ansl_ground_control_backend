# ADR-001: Go for the core services and the edge agent

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

The master plan asks for a Go-first backend. The edge needs a static binary that runs on a NUC, a Jetson or a Raspberry Pi.

## Decision

All services and `orgcs-edge` are written in Go 1.26 and built statically with `CGO_ENABLED=0`. The services are modules inside one Go module and ship as two binaries (`orgcs`, `orgcs-edge`).

## Consequences

One language for server and edge. Both share the `urp` package (validation, checksums), so the server and the robot always compute the same checksum. ROS 2 is not embedded in Go (see ADR-006).

## Notes

The module can be split per service once each service has its own team.
