# ADR-006: Universal Robot Protocol, coordinates and timestamps

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

We need one contract for many autopilots and vehicle types, without silent sign flips.

## Decision

URP v1 (`proto/orgcs/urp/v1`): WGS84 with an explicit altitude reference. Body velocity in FLU, attitude in ENU. Heading in degrees, clockwise from true north. Every frame has a header (`sequence`, `session_id`, source time, monotonic time). The server **does not trust the robot clock**: freshness and liveness use the time the server received the frame. ENU↔NED and FLU↔FRD conversions live in `urp/frames.go` with golden tests. The mission checksum is the SHA-256 of the deterministic protobuf encoding of items, fence, defaults and vehicle type.

## Consequences

The MAVLink adapter converts explicitly. NaN/Inf values are always rejected.

## Notes

Changing how the checksum is encoded is a breaking protocol change.
