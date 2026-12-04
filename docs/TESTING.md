# Testing

## How to run

```bash
make test               # unit (no infrastructure needed)
make test-race          # unit + race detector
make test-integration   # e2e: starts NATS + PostGIS through compose
make smoke              # running Docker stack, real Keycloak token, through the gateway
```

## Test layers

| Layer | Location | What it covers |
|---|---|---|
| Unit: protocol | `internal/urp` | State validation (nested NaN/Inf, spoofed robot_id, ranges), ENU↔NED and FLU↔FRD golden tests, heading↔yaw, quaternions, SequenceTracker, mission checksum (ignores identity, sensitive to positions) |
| Unit: geometry | `internal/geo` | Haversine, destination/bearing round trip, ENU round trip, polygon contains, segment intersection, self-intersection |
| Unit: edge safety | `internal/edge/agent` | **Guard**: no lease, wrong lease, wrong operator, expired, skew, out of bounds, wrong mode, e-stop, other robot, unsupported kind, replay/reorder, refused commands do not consume a sequence, lease expiry on a monotonic clock, revoke/supersede, late grants, STOP without a lease but still time-checked, parameters only while disarmed. Outbox. Camera pipeline cleanup |
| Unit: PX4 adapter | `internal/edge/adapters/mavlink` | Mission upload + read-back against a fake PX4, interrupted uploads, RC takeover, web-selected Mission/AI, tuning parameters, camera list parsing |
| Unit: simulator | `internal/edge/adapters/simulator` | Motion follows heading, Hold stops the vehicle, UGV mission completes and returns home, tampered missions refused, UAV takeoff → waypoint → land → auto disarm, no disarm in flight, GPS dropout, every generated state is valid, e-stop, AI mode pauses a mission |
| Unit: services | `internal/services/*` | Mission validation matrix (11 error kinds, UAV rules, robot capabilities), QGC round trip and unsupported items, WKT lon/lat. Setpoint limits, hazardous commands, ACK mapping, parameter command policy. Telemetry coalescing/rate limiting/freshness ordering/overflow, ingest + FRESH→STALE→OFFLINE. Fleet liveness. Alert hysteresis and debounce. LiveKit token claims |
| Unit: platform | `internal/platform/*` | Role matrix, fail-closed robot access, bearer parsing, immutable dev verifier, config refusing dev auth in production, hub dropping slow consumers |
| **Integration (e2e)** | `test/integration` | 6 services + real NATS + PostGIS + 2 simulated robots with their own NATS credentials, driven through Connect clients (see below) |
| Smoke | `scripts/smoke.sh` | Full Docker stack: Caddy, Keycloak OIDC, per-service DB roles |
| Browser | `frontend/tests` | Playwright against a stubbed backend (frontend repository) |

## Exit-gate evidence

`TestEndToEnd` verifies:

| Exit gate | Subtest |
|---|---|
| S2: robots announce capabilities over authenticated messaging | `robots come online with capabilities` |
| S2: malformed frames are refused | unit `TestValidateState` + metric `orgcs_nats_messages_total{result="rejected"}` |
| S3: users cannot see or drive robots they have no access to | `robot isolation between groups` |
| S3: ONLINE/STALE/OFFLINE are right when heartbeats stop | unit `TestLivenessTransitions`, `TestIngestAndFreshness` |
| S4: live telemetry without misleading timestamps | `live telemetry stream` + freshness on the server clock |
| S5: users without access cannot open a track | `camera tokens are scoped` |
| S6: invalid missions cannot be published; ACK matches the checksum; server state is separate from robot state | `mission lifecycle with checksum ack` |
| S7: every command without a lease is refused | `lease is exclusive`, `edge rejects ... forged` |
| S7: no stale command is executed | `edge rejects stale, replayed and forged commands` |
| S7: local fail-safe when commands stop | `teleop and watchdog fail-safe`, `lease release revokes control on the edge` |
| Full audit, refused commands included | `denials are audited` |

## Not covered yet

- SITL/HIL for PX4/ArduPilot/ROS 2 (only the fake PX4 so far).
- Chaos tests beyond the stress scenario (clock skew): `drop_percent` and `latency` in `sim-fleet.json` are a starting point.
- Glass-to-glass video latency.

## Stress test (`make stress`)

`backend/test/stress` drives a running stack (`make up`) and checks **correctness under load**, not only that it stays up. While the test runs, `make stress` disables the per-IP rate limit (the tool runs from a single IP to simulate many browsers), then turns it back on afterwards. The simulated robots run in their own process, so the load generator cannot starve their heartbeats. `make stress-cleanup` removes the `stress-*` robots.

| Scenario | Checks |
|---|---|
| fleet | N robots (default 300 × 10 Hz) register and come ONLINE |
| streams | 300 WatchTelemetry + 300 WatchFleet: no broken streams, delivery rate, data age |
| api | 128 workers on read RPCs: p99, 0 errors |
| lease | 50 robots × 20 concurrent AcquireLease from 2 operators: exactly one holder each; 20 Hz setpoints; robot A's lease refused on robot B |
| mission | 10 concurrent edits of one revision: exactly one wins. 20 concurrent uploads to one robot: one live upload, robot checksum == server. 5 concurrent MISSION_START: executed once |
| isolation | a viewer polls and streams during load and only ever sees the robots shared with it |
| chaos | restart NATS, telemetry, Postgres in turn: recovery time, no stuck leases |

Results on 2026-11-20 (16-core PC, whole stack + observability on the same host, 300 robots, 3000 state msg/s):

| Measurement | Result |
|---|---|
| Telemetry streams | 7.6 million updates in 45 s, 0 broken, data age p95 137 ms |
| API | ~4900 req/s with 128 workers, 0 errors; p99: ListRobots 266 ms, the rest < 80 ms |
| Setpoints | 50 robots × 20 Hz, p99 1.5 ms |
| Recovery | NATS 1.6 s, telemetry 1.0 s, Postgres 1.5 s, all 300 robots ONLINE again |
| Per-IP rate limit (enabled) | one IP at ~29 000 req/s is throttled; a request from another machine (NUC) still goes through |

Bugs found and fixed by this test:
1. **Concurrent uploads to one robot** deadlocked Postgres (19/20 `internal` after 11 s), and the server's "live" upload differed from the mission the robot held. Fix: at most one pending upload per robot (`uploads_one_pending_per_robot` partial unique index); a second upload gets `aborted`; status updates take an advisory lock per robot.
2. **API read bursts made healthy robots look STALE/OFFLINE.** Heartbeats waited on the same lock as `ListRobots`, which cloned 300 robots while holding it. That made leases fail with "robot is OFFLINE". Fix: heartbeats use their own lock (`liveMu`); the registry is copy-on-write and is cloned outside the lock.
