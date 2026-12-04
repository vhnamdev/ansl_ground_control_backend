# Progress by stage

Updated 2026-11-21. Legend: ✅ done with evidence · 🟡 partly done · ⬜ not started.

| Stage | Scope | Status | Done | Remaining |
|---|---|:-:|---|---|
| 0 | Discovery, ADRs | 🟡 | ADR-001…012, SAFETY_BOUNDARY, SECURITY, ARCHITECTURE | Persona PRD, DATA_INVENTORY from the real robots, measured SLOs |
| 1 | Repo, CI, local infrastructure | ✅ | Compose with profiles, Makefile, `.env.example`, CI (lint, test, race, integration, buf, docker, govulncheck) | SBOM and license scan |
| 2 | URP v1 + simulator | ✅ | URP proto, edge agent, seeded UGV/USV/UAV simulator, fault injection, per-robot NATS ACLs, malformed frames rejected, `min/max_protocol` compatibility check (e2e), simulated charging | — |
| 3 | Fleet, login, RBAC | ✅ | Three roles: admin/member/viewer. **Private fleets**: every robot has exactly one owner (members register their own robots), VIEW/DRIVE sharing, the admin can transfer and see everything but never drives. Users page (admin creates/deletes accounts, resets passwords); "Forgot password" waits for admin approval before the reset link is sent. Robot keys through **NATS auth callout** (revoking disconnects at once). Request ids prevent duplicate commands and uploads | — |
| 4 | Live telemetry | ✅ | Validation, freshness against the server clock, throttled streams, partitioned and downsampled history, self-hosted maps (Martin + PMTiles, ADR-010). Frontend: satellite basemap (Esri, configurable), one color per robot, driven path over the planned route, numbered waypoint pins, robot cards on the map, mode bar | Detailed charts |
| 5 | Self-hosted cameras | 🟡 | LiveKit 1.13, per-camera tokens, simulated cameras, **ugv-201 front camera live** (`orgcs-camera`, H.264 over LiveKit), camera in a corner of the full-screen map | Latency measurement, TURN |
| 6 | Mission planner | ✅ | Validation (geofence, vehicle type, capabilities), immutable versions, PostGIS routes, upload with checksum ACK, run-state tracking, QGC import/export, simple Upload → Start flow in the UI | — |
| 7 | Control + safety (sim) | ✅ backend | Exclusive lease, TTL, sequence numbers, edge Guard, watchdog, STOP, audit, e2e for stale/replayed/forged commands | Gamepad dead-man switch, independent review |
| 8 | Real UGV | 🟡 | Three operating modes: MANUAL (RC switch, overrides everything), MISSION and AI (chosen on the web). Native PX4 missions (upload + read-back + start/pause/resume/abort) behind `ORGCS_EDGE_MAVLINK_CONTROL=mission`. Tuning from the web while disarmed (speed, turn gain). ugv-201: agent as a systemd service on the NUC, auth callout + TLS, Tailscale for 4G. First outdoor mission run on 2026-11-21 (upload from the GCS, RC takeover verified) | PX4 failsafes for RC and data-link loss, GPS antenna placement, voice/text commands to the UGV coordinator (designed, not built), no-GPS local map |
| 9 | 2D/3D sensors, AI | ⬜ | `SensorCapability` in URP | LiDAR stream, AI overlay |
| 10 | USV/UAV | 🟡 | USV/UAV simulator and capabilities, dedicated panels (`UsvState`/`UavState`), UAV mission rules | Real adapters |
| 11 | Replay & analytics | 🟡 | State history, event log, SeaweedFS (S3) object storage + `objstore` client with integration tests | Synchronized timeline, export, video recording |
| 12 | Multi-robot ops | 🟡 | Per-robot leases, fleet stream | Handover, group missions, load tests |
| 13 | Plugin SDK | ⬜ | Adapter interface | Manifest, registry |
| 14 | Production hardening | 🟡 | Per-IP rate limits, per-service NATS users (least privilege, with negative checks), robot nkeys, NATS TLS with a private CA, production refuses dev secrets, `gen-secrets.sh`, production overlay (automatic HTTPS, production Keycloak, internal ports closed, tried end to end). Prometheus + Grafana + Loki + Tempo + OTel traces, 10 alert rules | TURN, alert delivery, automated backups, SBOM/license scan, chaos tests |

|**Milestones:** M0 ✅. M1 ✅. M2 ✅ on the simulator, waiting for an independent safety review.

**Phase 1 Web Teleoperation:** IMPLEMENTED — E2E VALIDATION PENDING
- Phase 1a Fly/Drive Dashboard: ✅ IMPLEMENTED — BUILD & TYPECHECK PASS
  - ✅ Dashboard render ở Ground Control Page
  - ✅ Backend Mode: tái sử dụng BackendTelemetryPanel với telemetry thực tế
  - ✅ Demo Mode: hoạt động độc lập với data.mock
  - ✅ Không có duplicate dashboard
  - ✅ Fix: Badge className (removed armed-badge, fresh-badge)
  - ✅ Fix: VehicleType so sánh với string literal ("ugv"/"usv"/"uav")
  - ✅ Fix: Robot.type so sánh với "UGV"/"USV"/"UAV" (không phải lowercase)
  - ✅ Timestamp: receivedAt (seconds/nanos) cho age tính toán
  - ✅ TypeScript: PASS, Build: PASS
