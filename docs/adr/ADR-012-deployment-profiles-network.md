# ADR-012: Deployment profiles, TURN and VPN

- **Status:** Accepted
- **Date:** 2026-11-13

## Context

Some labs are LAN-only, others need Internet access.

## Decision

`dev`: compose, HTTP, optional dev auth. `lab`: compose on a LAN server, `LIVEKIT_NODE_IP` set to the LAN IP, robots on their own network. `internet`: Caddy with a domain (ACME), NATS TLS, robots dial out through a VPN (WireGuard or Tailscale) with no inbound port open on the robot, TURN for WebRTC. K3s only once there is a measured need.

## Consequences

The Internet profile has no dedicated configuration files yet (Stage 14).
