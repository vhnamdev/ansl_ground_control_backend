# Architecture

This document describes **what is implemented**. The full direction is in the [MASTER_PLAN_V1](MASTER_PLAN_V1.md); the reasoning behind decisions is in [adr/](adr).

## 1. Components

| Component | Binary / image | Responsibility | Storage |
|---|---|---|---|
| **fleet** | `orgcs fleet` | Robot registry, ownership and sharing, capabilities, connectivity (from heartbeats), robot keys (auth callout), IdentityService | schema `fleet` + KV `fleet_registry` (only writer) |
| **users** | runs inside `orgcs fleet` | Admin account management through the Keycloak Admin API, password reset requests | schema `fleet` |
| **telemetry** | `orgcs telemetry` | Ingest + validate state/health, latest values, freshness, throttled streams, 1 Hz history | schema `telemetry` (partitioned by day) |
| **mission** | `orgcs mission` | Drafts, validation, immutable versions, upload with checksum ACK, run-state tracking | schema `mission` (+ PostGIS routes) |
| **control** | `orgcs control` | Exclusive leases, command lifecycle, sequences, setpoints | schema `control` |
| **media** | `orgcs media` | Camera catalog, per-camera LiveKit tokens (viewer + publisher) | — |
| **audit** | `orgcs audit` | Stores audit entries + robot events from JetStream, alert engine | schema `audit` |
| **gateway** | Caddy | One origin for the browser, routing by Connect service, TLS | — |
| **tiles** | Martin | PMTiles vector tiles for the lab area at `/tiles/*`. The gateway serves styles, fonts and sprites at `/map/*` (ADR-010) | — |
| **edge agent** | `orgcs-edge` | Runs on the robot: telemetry, Guard (lease/TTL/seq/mode/bounds), watchdog, event outbox, camera publisher | — |
| **simulator** | adapter inside `orgcs-edge` | Kinematic UGV/USV/UAV, missions, fault injection | — |

The same code runs two ways:

- `orgcs all`: one process, for development.
- One container per service in compose. The Caddy gateway routes by the `/orgcs.api.v1.<Service>/` prefix.

## 2. Data ownership (ADR-002)

- Each service owns **one schema** and, when deployed, **one Postgres role** with rights on that schema only (`deploy/postgres/init/00-init.sh`). No service reads or writes another service's tables.
- Shared data travels through **read models on NATS**:
  - `fleet_registry` (JetStream KV): fleet writes, the other services watch it (`internal/fleetview`). Robot permission checks on the hot path need no synchronous RPC.
  - Audit: every service publishes `audit.<service>.<action>` to the `AUDIT` stream. Only the audit worker writes to the database.
  - Robot events: the `ROBOT_EVENTS` stream (`robot.*.event`). Mission (durable consumer `mission-service`) and audit (durable consumer `audit-worker-events`) read it independently and handle it idempotently by `event_id`.

## 3. Data flows

### Telemetry (Core NATS, at most once)

```text
adapter.State() --10 Hz--> agent (Header: seq, session, monotonic) --> robot.<id>.telemetry.state
  --> telemetry: registered robot? -> ValidateState (NaN/Inf, ranges, header matches subject) -> increasing sequence?
      -> latest[robot] (receive time = server clock) -> subscribers (latest wins, rate-limited per robot)
      -> history (1 Hz, batched COPY every second)
```

- Robots are never trusted about time. Freshness and connectivity use the server clock.
- The agent disables the NATS reconnect buffer. Telemetry produced while offline is dropped, never replayed as live data. Events are kept in an outbox and resent (JetStream dedups by `Nats-Msg-Id`).

### Control (Core NATS, never JetStream)

```text
Browser --SendSetpoint--> control: RBAC -> robot visible/enabled -> capability frame/limits
        -> UPDATE active_leases SET sequence=sequence+1 WHERE lease, robot, operator, not expired   (one atomic statement)
        -> publish robot.<id>.control.setpoint {lease, seq, issued_at, expires_at, ttl}
   edge Guard: lease matches and is live (monotonic clock) -> |now-issued| ≤ 2s -> before expires_at
        -> seq > last -> mode allowed -> within limits -> adapter.ApplySetpoint
   edge watchdog (50 Hz): no valid setpoint -> adapter.Hold() + watchdog.tripped event
```

Discrete commands (`IssueCommand`) use NATS request-reply with a `CommandAck`. Leases are re-broadcast every 2 s so a reconnecting edge catches up. Details: [SAFETY_BOUNDARY](SAFETY_BOUNDARY.md).

### Missions

```text
draft(revision n) --Publish--> versions(v, checksum=sha256(canonical items+fence+defaults), PostGIS route)
  --Upload--> robot.<id>.mission.upload (request) --> robot recomputes the checksum --> ACK
  --> uploads: PENDING -> ACKNOWLEDGED | REJECTED | TIMEOUT
  --MissionStart(id, version, checksum) through control--> robot checks again --> mission.* events --> uploads: ACTIVE -> COMPLETED...
```

### Media

```text
edge: request robot.<id>.media.publisher_token --> media checks registry/camera --> publish-only JWT (room cam-<robot>-<camera>)
edge runs an external publisher (GStreamer / lk / orgcs-camera) with $LIVEKIT_TOKEN --> LiveKit SFU
browser: OpenCameraSession --> subscribe-only JWT for that room --> livekit-client
```

Video never goes through the backend or the edge agent.

## 4. NATS subjects and permissions

| Subject | Direction | Notes |
|---|---|---|
| `robot.<id>.announce` | robot → | Identity + capabilities (on connect and every 15 s) |
| `robot.<id>.telemetry.state` | robot → | RobotState around 10 Hz |
| `robot.<id>.health` | robot → | Doubles as the heartbeat, around 1 Hz |
| `robot.<id>.event` | robot → | Kept by the `ROBOT_EVENTS` stream |
| `robot.<id>.control.ack` | robot → | Refused setpoint notices |
| `robot.<id>.media.publisher_token` | robot ⇄ | Request/reply |
| `robot.<id>.control.lease` | → robot | Grant/renew/revoke |
| `robot.<id>.control.setpoint` | → robot | Fire and forget |
| `robot.<id>.control.command` | → robot ⇄ | Request/reply CommandAck |
| `robot.<id>.mission.upload` | → robot ⇄ | Request/reply MissionUploadAck |
| `audit.<service>.<action>` | service → | `AUDIT` stream |

Each robot gets its own NATS identity (an nkey admitted through auth callout, see the [enrollment runbook](runbooks/ENROLL_ROBOT.md)):

- It may publish only `robot.<id>.>`, except its own control subjects.
- It may subscribe only to its own control and mission subjects and `_INBOX.<id>.>`.

`robot_id` is restricted by a regex so it can never contain `.`, `*` or `>`.

## 5. Observability

- `/metrics` (Prometheus) on every service: `orgcs_rpc_duration_seconds`, `orgcs_rpc_streams_active`, `orgcs_nats_messages_total{kind,result}` (accepted/rejected/dropped/unregistered), `orgcs_control_commands_total{kind,status}`, `orgcs_control_leases_active`, `orgcs_fleet_robots{connectivity}`.
- `/healthz` (liveness) and `/readyz` (DB + NATS).
- slog JSON logs (`ORGCS_LOG_JSON=true`), tokens are never logged.
- OpenTelemetry traces to Tempo, logs to Loki, Grafana dashboards: see [runbooks/OBSERVABILITY.md](runbooks/OBSERVABILITY.md).

## 6. Adding a new kind of robot

1. Write an adapter implementing `internal/edge/adapter.Adapter` and declare a detailed `CapabilitySet` (frames, limits, modes).
2. Register the robot and enroll its key ([runbook](runbooks/ENROLL_ROBOT.md)).
3. **No changes** are needed in fleet, telemetry, mission, control, media or the frontend as long as the vehicle fits the existing URP fields. The UI follows the capabilities.
