# ADR-005: Self-hosted LiveKit for the media plane

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

We need a WebRTC SFU with many viewers and no paid cloud service.

## Decision

LiveKit server OSS (`deploy/livekit`); each camera is a room named `cam-<robot>-<camera>`. The media service issues HS256 JWTs (signed locally, no SDK) with minimal grants: viewers can only subscribe (10-minute TTL), robots can only publish (fetched over NATS, the robot is identified by the subject). The edge runs an external publisher (GStreamer, `lk` or `orgcs-camera`) and passes it `$LIVEKIT_TOKEN`.

## Consequences

Video never goes through the backend. A token never covers more than one camera. The simulated dev cameras use `lk --publish-demo`.

## Notes

TURN/coturn for Internet access: ADR-012.
