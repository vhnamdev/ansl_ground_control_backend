# Architecture Decision Records

| ADR | Decision | Status |
|---|---|---|
| [ADR-001](ADR-001-go-backend-and-edge.md) | Go for the core services and the edge agent | Accepted |
| [ADR-002](ADR-002-service-boundaries-data-ownership.md) | Service boundaries and data ownership | Accepted |
| [ADR-003](ADR-003-connectrpc-grpc-protobuf-buf.md) | ConnectRPC + Protobuf + Buf; no separate BFF | Accepted |
| [ADR-004](ADR-004-nats-core-vs-jetstream.md) | NATS Core for live data, JetStream only for events and audit | Accepted |
| [ADR-005](ADR-005-livekit-self-hosted-media.md) | Self-hosted LiveKit for the media plane | Accepted |
| [ADR-006](ADR-006-urp-coordinates-timestamps.md) | Universal Robot Protocol, coordinates and timestamps | Accepted |
| [ADR-007](ADR-007-control-lease-expiry-local-safety.md) | Leases, command expiry and local safety | Accepted |
| [ADR-008](ADR-008-keycloak-oidc-device-identity.md) | Keycloak OIDC for people, separate credentials for robots | Accepted |
| [ADR-009](ADR-009-postgres-postgis-retention.md) | PostgreSQL/PostGIS and retention | Accepted |
| [ADR-010](ADR-010-self-hosted-maps.md) | Self-hosted maps | Accepted |
| [ADR-011](ADR-011-extension-boundaries.md) | Extension boundaries (adapters and plugins) | Accepted |
| [ADR-012](ADR-012-deployment-profiles-network.md) | Deployment profiles, TURN and VPN | Accepted |

New ADR template: Context → Decision → Consequences. Accepted ADRs are not edited; a changed decision gets a new ADR that supersedes the old one.
