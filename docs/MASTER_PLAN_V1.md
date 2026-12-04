# OPEN ROBOT GCS: MASTER PLAN V1.0

> **Project:** Web-based Ground Control Station & Multi-Robot Platform  
> **Written:** 2026-11-13  
> **Status:** Initial architecture design and roadmap, not evidence of an implemented system  
> **Scope:** UGV / USV / UAV; PX4, ArduPilot, ROS 2 and robots with custom controllers  
> **Constraint:** All core software is **open source and self-hostable; no paid SaaS is required**.

---

## Contents

1. [Overview and vision](#1-overview-and-vision)
2. [Architecture principles](#2-architecture-principles)
3. [Product scope and modules](#3-product-scope-and-modules)
4. [Technology stack: proposed V1 choices](#4-technology-stack-proposed-v1-choices)
5. [Overall system architecture](#5-overall-system-architecture)
6. [Backend microservices](#6-backend-microservices)
7. [Robot edge agent and adapters](#7-robot-edge-agent-and-adapters)
8. [Universal Robot Protocol](#8-universal-robot-protocol)
9. [Telemetry, video, sensor and control data flows](#9-telemetry-video-sensor-and-control-data-flows)
10. [Frontend and user experience](#10-frontend-and-user-experience)
11. [Safety, security and control authorization](#11-safety-security-and-control-authorization)
12. [Storage, monitoring and deployment](#12-storage-monitoring-and-deployment)
13. [Staged roadmap](#13-staged-roadmap)
14. [Test matrix and quality criteria](#14-test-matrix-and-quality-criteria)
15. [Repository layout, workflow and ADRs](#15-repository-layout-workflow-and-adrs)
16. [Cost and open-source governance](#16-cost-and-open-source-governance)
17. [Risks, open research questions and out of scope](#17-risks-open-research-questions-and-out-of-scope)
18. [Definition of done and kickoff checklist](#18-definition-of-done-and-kickoff-checklist)
19. [References](#19-references)

---

## 1. Overview and vision

### 1.1 Product idea

Build **Open Robot GCS**, a browser-based platform for controlling and monitoring robots, inspired by the QGroundControl (QGC) workflow but extended to be:

- **Web-first**: usable from a PC, laptop or tablet, with a layout that adapts to the screen.
- **Multi-robot / multi-vehicle**: UGVs, USVs, UAVs, many robots in different places.
- **Multi-protocol**: PX4/ArduPilot through MAVLink, ROS 2 through an adapter, custom controllers through plugins.
- **Real-time and multimodal**: GPS, state, IMU, speed, battery, camera, LiDAR, AI perception, missions, logs.
- **Remote operation**: monitoring, mission planning and execution, controlled driving over LAN/Internet.
- **AI-aware**: path planning, obstacle avoidance, detections, RL policy state, Safety Supervisor and decision reasons when that data is available.
- **Self-hosted, no mandatory service fees**: the deploying organization controls all core software and data.
- **Extensible**: new robots, sensors, visualizers, controls and AI algorithms through adapters/plugins with stable data contracts.

### 1.2 Target use cases

1. **Single UGV in the lab:** NUC + Pixhawk 6X/PX4 + ROS 2 Humble + Livox MID360; view GPS/camera/LiDAR, drive under an approved procedure.
2. **USV research:** waypoint routes, surge/sway/yaw/yaw rate, clearance, PF/OA/DIST/coordinator/safety state, experiment data.
3. **UAV flight monitoring:** GPS, altitude, battery, attitude, flight modes, camera; control only after a UAV safety specification is approved.
4. **Multi-robot fleet:** one dashboard for many robots; viewers, drivers, technicians and administrators have different rights.
5. **Research replay:** mission events, telemetry, video and AI data synchronized to reproduce experiments and compare planned and actual trajectories.

### 1.3 Technical goals

- Adding a robot type **must not require changes to the frontend/backend core** when it is described with standard capabilities and an adapter.
- The cloud backend is never a required part of the local real-time control loop.
- Hazardous actions need permissions, precondition checks, ACK/NACK feedback, logs and fail-safes.
- Support **LAN-only**, **private VPN** and **public Internet with appropriate security**.
- Scale telemetry, video and business services independently.
- A simulator and synthetic data let most of the system be developed **without powering a real robot**.

### 1.4 Non-goals for the first phase

- No rewrite of PX4, ArduPilot, ROS 2, motor firmware or the existing Safety Supervisor.
- The web STOP button does not replace a physical E-stop.
- No claim of hard real-time control over the Internet.
- No blockchain, full physics digital twin or swarm AI in the MVP.
- No copying of QGC's UI or source; only its functions as reference and compatible formats where needed.

---

## 2. Architecture principles

| Code | Principle | Design consequence |
|---|---|---|
| P01 | **Go-first backend** | Core services, gateway and robot agent are mostly written in Go. |
| P02 | **Open source / self-hosted** | No lock-in to LiveKit Cloud, Firebase, Supabase Cloud or paid map APIs. |
| P03 | **Edge-first safety** | The robot keeps handling safety and its local controller when the server is gone. |
| P04 | **Three separate data planes** | Telemetry/events, video/audio and control have their own pipelines. |
| P05 | **Contract first** | Protobuf + Buf, with versions, a compatibility policy and code generation. |
| P06 | **Capability driven** | Robots declare what they can do; the UI shows the matching features. |
| P07 | **Event driven** | Core NATS for live data; JetStream for events that must be durable/replayable. |
| P08 | **No stale actuation** | Expired setpoints/joystick input are never replayed. |
| P09 | **Zero trust** | Robots and people both have their own identities and permissions. |
| P10 | **Build small, scale when measured** | Clear microservice boundaries from the start; no early K8s/HA requirement. |
| P11 | **Observable and reproducible** | Logs, metrics, traces, recorded missions, versioned configuration. |
| P12 | **Safety before remote control** | Driving controls are enabled only after test gates and an operating approval. |

### 2.1 On microservices

Design **microservices with clear ownership**, but deploy them incrementally:

- Initial infrastructure: Docker Compose, one server, services in separate containers when useful.
- Split or scale out further only for isolation, availability or throughput needs.
- Avoid a "distributed monolith": no six services writing the same table, no long synchronous RPC chains on the critical path.
- One physical database server per service is not required: share one PostgreSQL instance but **separate logical schemas, users and migration ownership**.

---

## 3. Product scope and modules

### 3.1 Required: MVP

| Module | Description |
|---|---|
| Identity/Login | Sign-in, roles, sessions and device enrollment. |
| Fleet | Robot list, online/offline/stale state, details and capabilities. |
| Live Telemetry | Position, heading, velocity, battery, mode, faults, health. |
| Map | Self-hosted map, markers, tracks, coordinates, heading, read-only geofences. |
| Video | At least one camera over self-hosted WebRTC, with stream status. |
| Diagnostics | Link quality, last seen, CPU/memory, adapter health, events. |
| Simulator | Fake robots/telemetry/cameras/command acks for end-to-end tests. |
| Audit | Who viewed, who drove, who edited missions, which commands were sent/acknowledged. |

### 3.2 Control operations

| Module | Description |
|---|---|
| Mission Planner | Waypoints, routes, geofences, upload/download, preview, validation. |
| Teleoperation | Joystick/gamepad, operator lease, dead-man switch, command expiry. |
| Control Mode | Manual/Assisted/Auto/RTL/Hold… depending on capabilities and driver. |
| Mission Execution | Start/pause/resume/cancel only when the robot and adapter really support them. |
| Alerts | Low battery, bad GPS, link loss, stale sensors, controller faults. |

### 3.3 Research and extensions

| Module | Description |
|---|---|
| 2D/3D Sensor Viewer | LaserScan, occupancy grids, downsampled point clouds. |
| AI/RL Monitor | Detections, active policy, confidence, target path, safety overrides. |
| Replay & Analytics | Shared timeline, mission replay, charts, CSV/rosbag links/video. |
| Fleet Coordination | Team tasks, group status, coordination events. |
| Plugin Framework | Custom panels, robot adapters, sensor/AI schema extensions. |
| Digital Twin View | Planned vs actual in 3D, pose/obstacle scene; no physics simulation required yet. |

---

## 4. Technology stack: proposed V1 choices

> **Direction:** Go as the backend backbone, no mandatory SaaS. The list below is a set of proposed technical decisions (ADRs) that can change if benchmarks or a license review show a problem.

| Layer | Technology | Role | Status |
|---|---|---|---|
| Web UI | **Next.js + React + TypeScript** | Web app, SSR only where it fits; real-time UI on the client | Proposed |
| Styling | **Tailwind CSS + shadcn/ui** | Design system | Proposed |
| Frontend state | **Zustand + TanStack Query** | UI state + server data cache | Proposed |
| Map | **MapLibre GL JS** | GIS/map/waypoints | Proposed |
| Map hosting | **Martin + PMTiles/MBTiles** | Self-hosted tiles; offline packs | Proposed |
| 3D & plots | **Three.js / React Three Fiber; uPlot** | 3D scenes & telemetry charts | Proposed |
| Backend language | **Go** | Core microservices, API, ingestion, authorization | Decided |
| Browser API | **ConnectRPC** | Go ↔ browser (Connect protocol over HTTPS) | Proposed |
| Service RPC | **gRPC** | Go service ↔ Go service | Proposed |
| API contracts | **Protocol Buffers + Buf** | Schemas, code generation, lint/breaking checks | Proposed |
| Reverse proxy | **Caddy** | TLS, routing, gateway entrance | Proposed |
| Identity | **Keycloak** | OIDC, user identity, RBAC | Proposed |
| Messaging | **NATS Core** | Real-time pub/sub, command delivery | Proposed |
| Durable events | **NATS JetStream** | Event retention, consumer retry, replay | Proposed |
| Main DB | **PostgreSQL** | User mapping, fleet, missions, audit, config | Proposed |
| Geospatial | **PostGIS** | Geometry, zones, geographic queries | Proposed |
| Cache | **Valkey** (only when needed) | Ephemeral cache/rate limiting | Optional; avoid adding it too early |
| Object storage | **SeaweedFS S3 API** | Camera recordings, logs, assets | Later stage; the MVP can use the local filesystem |
| Camera real time | **Self-hosted LiveKit Server** | WebRTC SFU, many cameras/viewers | Proposed |
| Camera processing | **GStreamer** | Capture, convert/encode/publish pipelines | Proposed |
| TURN | **LiveKit's built-in TURN; coturn if needed** | NAT traversal | Depends on the network |
| Robot edge | **Go agent** | Local gateway, heartbeat, command safety | Decided |
| MAVLink | **Go MAVLink adapter**, evaluate gomavlib | PX4/ArduPilot messages, missions, modes | Adapter; verify API/version |
| ROS 2 | **rclpy/C++ ROS node bridge + local gRPC** | ROS topics/services/actions | Boundary decided; not forced to be Go-native |
| Observability | **OpenTelemetry + Prometheus + Grafana + Loki** | Metrics, traces, logs | Proposed |
| Packaging | **Docker + Docker Compose** | Dev/lab deployment | Decided |
| Cluster (later) | **K3s** | HA/scale when needed | Conditional |
| CI/CD | **GitHub Actions or a self-hosted runner** | Build/test/security scans | Proposed, runner depends on infrastructure |
| Secrets | Controlled environment/secret files; Vault OSS later | No committed secrets | Mandatory |
| VPN | **WireGuard** | Private control network, robots never exposed publicly | Proposed |

**Licensing and operations notes:**

- "Free" here means **no license purchase or mandatory cloud/SaaS subscription**. Servers, power, network, 4G/5G SIMs, hardware, domains and maintenance still cost money.
- LiveKit Server can be self-hosted without LiveKit Cloud.
- MapLibre is an engine; it needs its own properly licensed data/tiles. **Do not** default to unlimited public tiles; follow the map data license and attribution rules.
- With OpenStreetMap data, check the attribution rules, the ODbL license and the relevant tile server policies.
- RTSP/codec cameras, GPU encoders, mobile browsers and NAT/TURN need benchmarks before committing to latency figures.
- Review the dependency and license list for every release; do not assume every transitive library has the same license.

---

## 5. Overall system architecture

### 5.1 High-level diagram

```mermaid
flowchart TB
    B[Web Frontend\nNext.js + MapLibre + Three.js]
    P[Caddy / HTTPS / OIDC]
    G[Go API Gateway / BFF]
    F[Fleet Service]
    M[Mission Service]
    C[Control Service]
    T[Telemetry Service]
    V[Media Service]
    A[Audit / Alert Workers]
    N[(NATS Core + JetStream)]
    DB[(PostgreSQL + PostGIS)]
    FS[(Local Files / SeaweedFS)]
    LK[LiveKit Self-hosted]
    E[Go Robot Edge Agent]
    R[ROS 2 Bridge]
    ML[MAVLink Adapter]
    VP[Camera Publisher]
    HW[UGV / USV / UAV\nAutopilot · Sensors · Actuators]

    B <-->|ConnectRPC / WebSocket| P
    P <--> G
    G --> F
    G --> M
    G --> C
    G --> T
    G --> V
    F <--> DB
    M <--> DB
    C <--> N
    T <--> N
    T --> DB
    A <--> N
    A --> DB
    V --> LK
    V --> FS
    E <-->|Secure NATS| N
    VP -->|WebRTC media| LK
    B <-->|WebRTC| LK
    E --> R
    E --> ML
    E --> VP
    R <--> HW
    ML <--> HW
    VP <-- HW
```

> The diagram shows logical relations; a real deployment should avoid sending media/control through the API gateway when not needed. Control paths need their own permission and expiry mechanisms.

### 5.2 The three planes

| Plane | Technology | Data | Properties |
|---|---|---|---|
| **Data/Telemetry plane** | Protobuf → NATS Core / JetStream → Go service → stream | State, GPS, IMU, velocity, LiDAR summaries, events | Live data favors the newest value; only selected data is persisted |
| **Media plane** | Camera → GStreamer/publisher → LiveKit → WebRTC browser | Camera video/audio | Adaptive bitrate, viewer authorization, timestamps |
| **Control plane** | Web → Control Service → NATS Core → Edge Agent → local controller | Commands, operator leases, ACK/NACK | Old setpoints never replayed; timeouts and watchdog |

### 5.3 Two deployment topologies

**A. Lab/LAN only:**

```text
Browser -- LAN --> Lab Server (Go + NATS + PostgreSQL + LiveKit)
                          ^                       ^
                          | secure connection     | WebRTC
                          v                       |
                     UGV / USV / UAV -- cameras --+
```

**B. Over the Internet:**

```text
Operator -- HTTPS/VPN --> Remotely reachable server
                                 ^
                                 | the agent opens an outbound TLS connection
                                 |
                       Robot on a private network / 4G / 5G
```

- Robots never need an inbound port opened by default.
- Media connects directly or through TURN depending on NAT/firewalls.
- Without public reachability, a VPN or suitable network infrastructure, "access from anywhere" cannot be promised without extra infrastructure cost.

---

## 6. Backend microservices

### 6.1 Services in the first version

| Service | Owns | Example APIs/events | Storage |
|---|---|---|---|
| API Gateway/BFF | Auth verification, API routing, stream fan-out, throttling | `GET /health`, Connect endpoints | No business tables |
| Fleet Service | Robot registry, capabilities, connectivity, provisioning | `RegisterRobot`, `ListRobots`, `RobotSeen` | `fleet` schema |
| Mission Service | Draft/validate/version/publish missions, geofences | `CreateMission`, `ValidateMission`, `PublishMission` | `mission` schema + PostGIS |
| Control Service | Exclusive operator lease, authorization, command lifecycle | `AcquireLease`, `IssueCommand`, `CommandResult` | `control` schema + audit |
| Telemetry Service | Ingest, validation, normalization, live fan-out, retention | `TelemetryFrame`, `RobotState`, `SensorEvent` | `telemetry` schema/partitions |
| Media Service | Camera inventory, access tokens, recording policy | `OpenCameraSession`, `RecordingStatus` | `media` schema + object store |
| Audit/Alert Workers | Append-only operational events, policy-driven alerts | `SafetyEvent`, `AlertRaised` | `audit` schema |

**Do not build** a separate server/container per small feature table right away. Early on the gateway + Fleet/Mission/Control/Telemetry/Media can be 3–6 Go binaries; **boundaries and code contracts** matter more than the number of containers.

### 6.2 Mandatory service boundaries

- No service writes another service's tables directly.
- `control-service` is the source of truth for **operator leases**, **control authorization**, **command IDs** and ACK/NACK state; the edge may still refuse a command the backend authorized.
- `fleet-service` is the source of truth for the registry and capabilities; online status is a read model derived from heartbeats with `last_seen` and `stale`.
- `mission-service` tracks **draft vs validated vs published vs uploaded vs active**; "stored on the server" is never the same as "accepted by the robot".
- Media tokens are only issued for cameras the user may view; no shared unlimited token.
- NATS JetStream is never used to queue/retry live driving commands after the operator disconnects.

### 6.3 Example command states

```text
CREATED → AUTHORIZED → SENT → EDGE_ACCEPTED → APPLIED
                \        \           \          \
                 DENIED    EXPIRED      REJECTED   FAILED
```

- For control commands, distinguish `EDGE_ACCEPTED` from `APPLIED` according to the adapter's abilities; an ACK does not necessarily mean the motors did it.
- A command carries `command_id`, `robot_id`, `operator_id`, `lease_id`, `issued_at`, `expires_at`, `sequence`, `expected_mode`, `payload`.
- `MissionUpload` differs from `VelocitySetpoint`: the first needs a transactional/versioned/acknowledged workflow with conditional retries, the second **must never be retried after expiry**.

---

## 7. Robot edge agent and adapters

### 7.1 Why an edge agent?

Every robot runs a local edge agent (on a NUC/Jetson/Raspberry Pi/suitable companion computer). The agent is the **normalization and protection point** between the cloud and the robot system; it does not replace the existing controller.

Functions:

- Device identity, secure enrollment, connection keepalive, reconnect with backoff.
- Adapter discovery and capability announcement.
- Telemetry collection, validation, resampling, bandwidth budget, timestamp metadata.
- Receiving commands, checking lease/safety bounds/sequence/expiry, passing them to the controller.
- Local heartbeat/watchdog, link quality, health checks.
- Camera publisher configuration, optional local recording/diagnostics.
- Offline buffering **only for suitable logs/telemetry**; never buffering driving commands for replay.

### 7.2 Proposed adapter interface

```text
RobotAdapter
  identity()          -> RobotIdentity
  capabilities()      -> CapabilitySet
  stream_state()      -> RobotState + timestamp + quality
  stream_sensors()    -> typed SensorEnvelope
  get_health()        -> Diagnostics
  validate_command()  -> Allowed / Rejected(reason)
  execute_command()   -> CommandResult
  mission_operations()-> supported operations
  shutdown()          -> graceful close
```

Adapters declare **detailed capabilities**, not just booleans. For example `velocity_command` states its frame (`BODY_FLU`, `BODY_FRD`, `ENU`, ...), limits and supported modes.

### 7.3 First adapters

1. **Simulator adapter (first, mandatory):** simulated robots with deterministic data; injects network loss, latency, GPS loss, motor faults.
2. **MAVLink adapter:** PX4/ArduPilot, heartbeat, position, attitude, battery, commands/modes/missions depending on the vehicle type.
3. **ROS 2 adapter:** a local `rclpy` or C++ node subscribing/publishing the needed topics and talking to the Go agent over a Unix domain socket/local gRPC.
4. **Camera adapter:** V4L2/USB, RTSP, CSI, GStreamer/LiveKit publisher pipeline; one camera = one logical video track.
5. **LiDAR adapter:** ROS `LaserScan` / `PointCloud2`; downsampling, ROI, voxelization/summaries before data leaves for the Internet.
6. **Custom adapter:** a robot's own protocol wrapped behind a plugin/sandbox boundary.

### 7.4 Robots without a companion computer

Not every robot can run the Go agent. With only a flight controller/autopilot, an **on-site gateway** near the robot can speak MAVLink/serial and act as the edge agent. This topology is recorded at robot registration; the gateway runs the control checks, and its local safety guarantees must be validated separately.

### 7.5 The research UGV

Pilot first on **Pixhawk 6X + PX4 + Intel NUC Ubuntu + ROS 2 + Livox MID360 LiDAR**. During the telemetry phase the edge agent and bridges are **read-only**: no changes to production ROS nodes, PWM, firmware, service restarts or driving modes without a test plan and an operating approval.

---

## 8. Universal Robot Protocol

### 8.1 Goal

The Universal Robot Protocol (URP) is the **product's internal schema/contract**, not a replacement for MAVLink or ROS 2. Adapters translate from the native source into URP, and back for the commands that are allowed.

### 8.2 Message families

| Family | Proposed types | Notes |
|---|---|---|
| Identity | `RobotIdentity`, `DeviceIdentity` | `robot_id`, `robot_type`, adapter/firmware versions |
| Capabilities | `CapabilitySet`, `ControlCapability`, `SensorCapability` | Parameters, ranges, frames, units, permissions |
| State | `RobotState`, `Pose`, `Twist`, `BatteryState`, `ModeState` | Latest state; quality/staleness |
| Sensors | `LaserScanFrame`, `PointCloudChunk`, `OccupancyGrid`, `DetectionSet` | Streams depending on capabilities and data budget |
| Missions | `Mission`, `Waypoint`, `Geofence`, `MissionStatus` | Draft/version/CRC/checksum/ACK |
| Commands | `CommandEnvelope`, `CommandAck`, `ControlLease` | Safety envelope, expiry, idempotency |
| Events | `RobotEvent`, `SafetyEvent`, `ConnectionEvent` | Audit/retention |
| Media | `CameraDescriptor`, `VideoTrack`, `RecordingManifest` | Camera IDs, stream availability |
| Diagnostics | `HealthReport`, `LinkMetrics`, `AdapterStatus` | CPU/memory/sensor/stale rates |

### 8.3 Illustrative Protobuf (draft, not frozen)

```proto
syntax = "proto3";
package org.openrobot.gcs.v1;

message TimestampedHeader {
  string robot_id = 1;
  string source_id = 2;
  uint64 sequence = 3;
  int64 source_time_unix_ns = 4;
  int64 receive_time_unix_ns = 5;
  string frame_id = 6;
  string schema_version = 7;
}

message GeoPosition {
  double latitude_deg = 1;
  double longitude_deg = 2;
  double altitude_m = 3;
  string altitude_reference = 4; // e.g. MSL/ELLIPSOID/REL_HOME
}

message RobotState {
  TimestampedHeader header = 1;
  GeoPosition position = 2;
  double heading_deg_true_north = 3;
  double ground_speed_mps = 4;
  double battery_percent = 5;
  string vehicle_mode = 6;
  bool armed = 7;
  bool position_valid = 8;
}

message CommandEnvelope {
  string command_id = 1;
  string robot_id = 2;
  string operator_id = 3;
  string lease_id = 4;
  uint64 sequence = 5;
  int64 issued_at_unix_ns = 6;
  int64 expires_at_unix_ns = 7;
  string expected_mode = 8;
  bytes typed_payload = 9; // replace by oneof during contract freeze
}
```

> The real contract uses `oneof` for typed commands; `bytes typed_payload` above is only a placeholder to show the envelope. Avoid unconstrained strings for important enums. Never rely on wall-clock timestamps alone for freshness when device clocks drift; use monotonic age/clock sync and matching guards.

### 8.4 Space and time conventions

- GPS: WGS84 `latitude/longitude`; altitude always has an explicit reference.
- ROS usually uses ENU/body FLU, PX4 usually NED/body FRD: **adapters document and test the conversion**, no silent sign flips.
- Heading: a defined convention (true north, degrees, direction); attitude quaternions always name their frame.
- Speed in m/s, angular rate in rad/s; the UI may convert yaw/heading units, the wire contract stays consistent.
- Every frame: source timestamp, receive timestamp, sequence, source ID, quality flags; clock sync and stale indication.
- NaN/Inf, out-of-bounds positions, invalid sequences and unsupported frames are refused.
- `unknown`, `not_supported`, `sensor_fault` and `temporarily_unavailable` are distinct.

### 8.5 Proposed NATS subjects

```text
robot.<robot_id>.telemetry.state
robot.<robot_id>.telemetry.sensor.<sensor_type>
robot.<robot_id>.health
robot.<robot_id>.event
robot.<robot_id>.control.setpoint        # Core NATS only; short-lived
robot.<robot_id>.control.ack
robot.<robot_id>.mission.operation       # durable workflow by explicit contract
```

NATS authorization locks publish/subscribe rights per `robot_id` and role; no system-wide wildcard rights for every robot.

### 8.6 Versioning

- Contracts live in a `v1` namespace with semantic compatibility and Buf lint/breaking checks.
- CI generates the Go and TypeScript SDKs from Protobuf; no unreviewed API changes.
- Robots report `min_supported_protocol` and `max_supported_protocol`; the server picks a compatible version or refuses the connection with a reason.
- The API version is not the firmware version; adapters are released independently.

---

## 9. Telemetry, video, sensor and control data flows

### 9.1 Telemetry path

```text
PX4 / ROS 2 sensor
  → adapter on the robot
  → validation + normalization + resampling
  → Go edge agent (Protobuf)
  → NATS Core
  → Go telemetry service
  → typed binary stream
  → React store → MapLibre / gauges / charts
```

**History**: selected events/telemetry → JetStream and workers → partitioned PostgreSQL; large files → separate storage. Never write every high-rate sample into a SQL table without a sampling/retention policy.

**Starting rates for experiments**, not commitments:

| Data | Starting point | Tune according to |
|---|---|---|
| GPS/global position | 2–5 Hz | Real sensor rate, bandwidth |
| Attitude/heading/velocity | 5–20 Hz | UI, source rate, link |
| Battery/health | 0.5–2 Hz | State changes |
| 2D LiDAR viewer | 5–10 Hz | Resolution, browser CPU |
| 3D point cloud | ROI/voxel/downsample within a budget | Voxel size, point budget, latency |
| AI boxes/paths | Event-driven or 5–15 Hz | Inference rate |
| Joystick/setpoints | Defined by the local controller/contract | Link budget + safety; no single number for every robot |

### 9.2 Video path

```text
Robot USB/CSI/IP camera
  → GStreamer (capture/encode, hardware encoder preferred)
  → LiveKit publisher (robot-authenticated)
  → LiveKit server (self-hosted SFU + TURN when needed)
  → WebRTC browser subscribers
  → camera panel
```

- LiveKit is **not a telemetry database**; it handles real-time media.
- Carry the `capture timestamp`, `camera_id` and alignment metadata to sync video with telemetry/replay.
- Pick tracks on demand; lower resolution/FPS/bitrate on poor links.
- With depth cameras, distinguish a video rendering of the depth image from 3D depth/point clouds with units and calibration.
- Recording is a separate feature with storage quotas, a retention policy and access control.

### 9.3 Control path

```text
Operator UI (dead-man / joystick)
 → backend control service (OIDC, RBAC, exclusive lease, bounds)
 → Core NATS command channel (short-lived, no durable replay)
 → robot edge agent (lease, seq, expiry, expected mode, rate bounds)
 → ROS 2 / MAVLink local controller
 → CommandAck + feedback → UI / audit
```

**Mandatory distinctions:**

- `STOP MOTION` over the network is a software command that depends on connectivity; it **does not** replace a physical E-stop.
- Local hardware/software E-stops are designed and assessed for each robot.
- If the browser loses focus, the operator loses the lease, the video or control packets go stale, or the heartbeat times out: the UI releases control and the edge applies the approved fail-safe policy.
- The frontend never publishes directly to ROS 2 `/cmd_vel`, MAVLink servo outputs/PWM or actuator topics over a public network.
- `arm`, `takeoff`, `RTL`, `mission start` and `mode switch` have their own preconditions per robot type.

### 9.4 Data quality and error handling

- Telemetry shows `fresh / stale / invalid / unavailable` and the time of the last update.
- Video shows connection health and frame age when available; a frozen picture is never shown as "live".
- Timestamp sync good enough for replay needs a time-sync strategy (NTP/PTP where it fits).
- Backpressure: drop/downsample view-only telemetry before it can affect the command/safety path.
- Edge reconnects use jitter, backoff and dedup, and never flood the server.

---

## 10. Frontend and user experience

### 10.1 Main navigation

```text
Open Robot GCS
├── Overview             # Fleet dashboard
├── Live Operations      # Main map + cameras + telemetry + control
├── Missions             # Planner, simulator, execution states
├── Sensors              # LiDAR, occupancy grid, 3D, diagnostics
├── AI Monitor           # Detection, path, RL policies, safety states
├── Replay & Analytics   # Timeline, charts, events, export
├── Robots               # Enrollment, capabilities, firmware, adapters
├── Alerts & Audit       # Notifications, command trail
└── Administration       # Users, roles, tenancy, settings
```

### 10.2 Live Operations screen

Proposed layout:

- **Header:** user, selected robot, connection/security status, mode, battery, time.
- **Left sidebar:** fleet list, filters, online/stale/offline badges, robot selection.
- **Center:** MapLibre with GPS marker, heading, current track, waypoints, geofences, obstacle overlay.
- **Right panel:** camera tracks, camera selection, bandwidth quality, joystick **enabled only when permissions and safety gates allow it**.
- **Bottom timeline:** events, alarms, mission progress, command ACKs, telemetry graphs.
- **Expandable tabs:** 3D LiDAR, AI overlays, robot diagnostics.

### 10.3 UI driven by capabilities and permissions

Example:

```json
{
  "robot_id": "ugv-001",
  "robot_type": "UGV",
  "capabilities": {
    "telemetry": ["gps", "imu", "battery", "odometry"],
    "sensors": ["lidar_3d"],
    "cameras": ["front", "rear"],
    "controls": ["velocity_command", "hold"],
    "missions": ["waypoint_navigation"]
  }
}
```

The frontend renders by capability **and** role/operational state; a capability never grants control by itself. Beyond the shared schema it supports vehicle-specific panels: UAV altitude/attitude/flight modes, USV surge/sway, UGV steering/wheels.

### 10.4 Experience quality

- Stale connections are easy to spot; time, camera and robot ID are always clear.
- The dashboard still opens read-only when a robot is offline; historical data never pretends to be live.
- Technical warnings carry an error code, time, data source, severity and a way to see the logs.
- Accessibility and responsive layout: desktop is primary for teleop; mobile focuses on monitoring, and control on mobile needs its own gate.

---

## 11. Safety, security and control authorization

### 11.1 Permission model (initial proposal)

| Role | View data | Mission draft | Publish/start mission | Teleop | Device/admin |
|---|---:|---:|---:|---:|---:|
| Viewer | Yes | No | No | No | No |
| Researcher | Yes | Yes | By permission | Not by default | No |
| Operator | Yes | Yes | By policy | Yes while holding the lease | No |
| Maintainer | Yes | By policy | By policy | Only when granted | Assigned devices |
| Admin | Yes | Yes | By policy | **Never bypasses safety** | Yes |

> The implemented model is simpler: admin, member (owns and drives their robots, shares them) and viewer. See `docs/API.md`.

### 11.2 Robot enrollment

1. An admin (or the owning member) creates the robot record or a time-limited enrollment invitation.
2. The edge agent creates/protects a device key and authenticates with mTLS or a scoped credential.
3. The device identity is bound to the `robot_id`, a hardware fingerprint when available, and its allowed subjects/operations.
4. Rights to publish telemetry, receive commands and publish media are granted for that robot only.
5. Credentials can be rotated and revoked; devices can be disabled/quarantined; everything is audited.

No passwords, private keys or admin tokens in the repository. Edge identities are separate from user logins.

### 11.3 Control authority and safety boundaries

- At most **one active teleop lease** per robot at any time, with expiry and revocation.
- The control service checks RBAC, robot state, mode, mission conflicts, geography/geofence and organizational limits.
- The edge agent checks the local conditions **again**: mode, arming, ranges, command timestamp, sequence, available sensors, watchdog.
- Hazardous web actions need confirmation; confirmation never replaces the guards in code.
- On-link-loss behavior is a **contract per vehicle type and mode**; no single behavior is safe for UGVs, USVs and UAVs alike.
- The local controller keeps priority; manual override and the physical E-stop have a clearly assigned person.

### 11.4 Minimum threat model

- Credential theft, stolen browser sessions, unauthorized robot enrollment.
- Command spoofing/replay, operator race conditions, privilege escalation.
- Cloud outage, split brain, duplicated messages, packet loss/reordering/jitter.
- Camera privacy leaks, excessive bandwidth, malicious sensor payloads.
- A publicly exposed ROS bridge, uncontrolled actuator outputs, a compromised edge device.
- Map/video licensing violations, untrusted plugin code, denial of service.

### 11.5 Rules for real robot tests

- Simulator → SITL → hardware-in-the-loop (if available) → supervised real robot.
- Timeout, dead-man, network loss, stale video, stale GPS, wrong frame and out-of-range control tests must PASS before real teleop.
- No changes to PWM/firmware/CA values of a running system without an approved technical plan.
- An operator on site and a physical E-stop are required when trying new hazardous functions.

---

## 12. Storage, monitoring and deployment

### 12.1 Storage model

| Data | Where | Strategy |
|---|---|---|
| User/role mapping | Keycloak + app DB | Separate permissions and audit |
| Robot registry/capabilities | PostgreSQL | Versioned, unique identities |
| Missions/geofences | PostgreSQL + PostGIS | Geometry validation/versions |
| Telemetry history | Partitioned PostgreSQL | Retention, downsampling, indexes |
| Live connections/cache | In memory/NATS KV, Valkey when needed | TTL/staleness/leases with atomic guarantees |
| Durable events | NATS JetStream + DB writer | At least once; dedup/idempotent consumers |
| Video/log files | Local storage → SeaweedFS when scaling | Policies, encryption at rest as needed |
| Raw rosbag/MCAP | Robot/local files or object store | Metadata manifest + checksums |

JetStream is not the main database for every kind of data. Retention and backpressure are measured against the workload, and raw point clouds are never written continuously into PostgreSQL.

### 12.2 Observability

- **Metrics:** active robot connections, telemetry frames/s, drop ratio, queue depth, P50/P95/P99 latency, video bitrate/FPS, stream clients, CPU/RAM.
- **Tracing:** a `trace_id` from the request → control service → edge ack; the camera path uses its own media metrics.
- **Logs:** structured JSON, correlation IDs, no tokens or private data.
- **Alerts:** NATS disconnected, DB writer failed, camera unhealthy, edge heartbeat stale, command rejected, disk usage.
- **Audit:** user, robot, action, before/after when needed, refusal reason, timestamps, checksums/immutable log controls as appropriate.

### 12.3 Deployment profiles

| Profile | Components | Purpose |
|---|---|---|
| `dev` | Compose + simulator, mock camera, local DB | Coding + deterministic CI |
| `lab` | Compose server + physical edge agents + private LAN/VPN | Real research use |
| `internet` | TLS reverse proxy, WireGuard, TURN, hardened credentials | Conditional remote observation/control |
| `cluster` | K3s, HA NATS/DB/media if needed | Scale and HA after benchmarks |

### 12.4 HA and recoverability

- Back up and restore the DB, NATS durable state, Keycloak configuration and object storage metadata.
- Deployment configuration as code; restore drills.
- Rolling upgrades check compatibility between the browser API, backend and edge protocol.
- A cloud/server failure must never make the edge replay an old command or lose its fail-safe.

---

## 13. Staged roadmap

> **Progress rule:** no guessed day counts. A stage is done only when its deliverables and **exit gate** are proven. Some UI stages can run in parallel; stages involving real robots follow the safety gates in order.  
> **Priority tags:** `[M]` = MVP, `[C]` = control-critical, `[E]` = extension.

### Stage 0: Discovery, requirements & ADR baseline `[M]`

**Goal:** settle what the product does, who uses it, which software must be self-hosted, the pilot robot and the safety limits.

**Work:**

- Personas: admin, researcher, operator, viewer, maintainer.
- The MVP dashboard/telemetry/camera, and what is not controlled yet.
- The pilot robot: simulator first; the NUC/PX4/ROS 2 UGV for the real-robot step.
- Architecture ADRs for Go, Next.js, NATS, LiveKit, Protobuf, Keycloak, PostgreSQL, MapLibre.
- Data inventory: topic/MAVLink sources, sample rates, units/frames, camera codecs, link/network, device resources.
- Preliminary threat model + safety boundary, and the commands forbidden in the first phase.
- **Measurable test SLOs** (not hard-coded before benchmarks): freshness, packet loss, video delay, command timeout, load.

**Deliverables:** `docs/PRD.md`, `docs/ARCHITECTURE.md`, `docs/adr/*`, `docs/SAFETY_BOUNDARY.md`, `docs/DATA_INVENTORY.md`.

**Exit gate:** the MVP scope and the safety owner are agreed; no ambiguity left about when the website may control hardware.

---

### Stage 1: Repository, CI, local infrastructure `[M]`

**Goal:** any developer can run the skeleton system on a fresh machine.

**Work:**

- Repository with Go modules, the Next.js app and shared protos.
- Docker Compose for the Go gateway, NATS, PostgreSQL, Keycloak, LiveKit dev, Caddy (unused services behind profiles).
- Buf lint + breaking checks; Go/TS type generation, pinned versions/lockfiles.
- CI: `go test`, staticcheck/lint, TypeScript typecheck, frontend unit tests, proto lint, container smoke test.
- Health/readiness endpoints, structured logging, a sample env file **without secrets**.
- License inventory/SBOM and basic dependency scanning.

**Deliverables:** bootable repository, `.env.example`, compose profiles, build/test scripts, `CONTRIBUTING.md`.

**Exit gate:** fresh clone + documented setup → services boot, health checks PASS, CI green, no committed secrets.

---

### Stage 2: Universal Robot Protocol V1 + simulator `[M]`

**Goal:** a virtual robot end to end, using the same protocol the real robots will use.

**Work:**

- Define and review the Protobuf for identity, capabilities, robot state, sensor envelope, events, commands/acks.
- Go edge SDK/agent skeleton and a simulator adapter with deterministic seeds.
- Simulate a moving robot, GPS, IMU, velocity, battery, mode, camera placeholder, drops/latency.
- NATS subject naming, per-robot authorization, reconnection/backoff.
- Contract tests, invalid/NaN/frame mismatch tests, protocol compatibility tests.

**Deliverables:** Proto V1 draft, generated SDKs, simulator CLI/service, fixtures, validation test suite.

**Exit gate:** the simulator connects over secure messaging, announces its capabilities and sends telemetry; malformed frames are shown to be refused; nothing is sent to hardware yet.

---

### Stage 3: Fleet service, login, web dashboard `[M]`

**Goal:** the website lists the simulated robots, with user permissions.

**Work:**

- Keycloak OIDC integration, app roles, device enrollment proof of concept.
- Fleet service: robot registry, last_seen, stale/offline, model, capability summary.
- Next.js app shell, UI components, fleet cards/list, robot selection, read-only status.
- Go gateway + ConnectRPC clients; API error handling/validation.
- Audit of logins, enrollments, unauthorized access attempts.

**Deliverables:** login, fleet page, robot detail page, registry DB migrations, access-control tests.

**Exit gate:** user A cannot reach robot B's data without permission; online/offline/stale are correct when heartbeats stop.

---

### Stage 4: Real-time telemetry + map & charts `[M]`

**Goal:** watch the simulated robots move on a map in real time.

**Work:**

- Go telemetry service: Protobuf validation, NATS subscriptions, stream delivery, latest-state read model.
- MapLibre + self-hosted test tiles/PMTiles, correct attribution.
- Live marker, heading, track, speed, battery, signal/freshness indicator, charts.
- Per-subscriber throttling/downsampling, reconnect and drop behavior.
- Optional PostgreSQL history writer + partition/retention baseline.

**Deliverables:** end-to-end live dashboard, latency/throughput metrics, DB migrations/scripts.

**Exit gate:** with the simulator, telemetry is never shown with a misleading time; a browser disconnect/reconnect needs no full reload; charts have accuracy/unit tests.

---

### Stage 5: Self-hosted camera & media `[M]`

**Goal:** watch camera video on the web without paid cloud media.

**Work:**

- Self-hosted LiveKit server; confirm the TLS/WebRTC/STUN/TURN topology.
- Publisher tests from a video file/test pattern, then USB/RTSP/GStreamer.
- Media service issuing camera tokens scoped to robot/camera/user with an expiry.
- Frontend: one camera, then several; track subscribe/unsubscribe, reconnect/error states.
- Measure glass-to-glass delay, bitrate, packet loss, NAT behavior; check the UI when video freezes/goes stale.

**Deliverables:** live camera page, media token API, GStreamer pipeline configs, LAN/VPN benchmark report.

**Exit gate:** a test camera plays from a simulated robot/test source to the browser through the self-hosted server; unauthorized users cannot open the track; the UI detects stale media.

---

### Stage 6: Mission planner & robot-safe mission workflow `[M]`

**Goal:** create, validate, store and version missions and check them against the simulator; real robots do not run them by default.

**Work:**

- Mission data model: waypoints, coordinate reference, route, geofence, speed, acceptance radius, mode fields.
- Map drawing/editor, undo/redo, import/export; QGC `.plan` read/write with test fixtures where needed.
- Backend validation: geographic bounds, invalid fields, waypoint order, geofence intersections, vehicle-specific capabilities.
- Mission workflow: draft → validate → publish → upload → acknowledged → active/completed/failed.
- Simulator mission execution/ACK + planned vs actual visualization.

**Deliverables:** mission editor, version history, simulator uploader, API integration tests.

**Exit gate:** an invalid mission cannot be published; the simulator's upload ACK matches the mission checksum/version; server storage status is never confused with robot run status.

---

### Stage 7: Control service + safety contract, simulator only `[C]`

**Goal:** get remote control right **before connecting real actuators**.

**Work:**

- Exclusive operator lease with atomic acquire/renew/revoke + lease owner UI.
- Typed command envelope, TTL/freshness, ordering, idempotency for transactional commands.
- Joystick/gamepad/dead-man; server authorization + edge validation; disabled when the tab is hidden or loses focus, per policy.
- Simulator tests: disconnects, reordered packets, high latency, duplicates, out-of-range values, stale video, stolen lease, safety mode mismatch.
- Local watchdog/fail-safe per robot type; manual override/hardware E-stop contract.
- Full audit of the command lifecycle, accepted vs applied, timeout vs rejected.

**Deliverables:** control service, simulator remote-control demo, hazard analysis, adversarial test suite.

**Exit gate (mandatory):** zero stale commands applied in the defined tests; every command without a lease refused; the local fail-safe works when the network is cut; **no real teleop before this gate**.

---

### Stage 8: Physical UGV pilot integration `[C]`

**Goal:** connect a real UGV to the website in order of increasing risk.

**Work:**

1. Install the Go edge agent on the NUC, **read-only** first; no changes to the production ROS/PX4 configuration.
2. ROS 2 bridge for pose/odom/health/LiDAR info; MAVLink adapter for heartbeat, GPS, attitude, battery.
3. Real camera tests, cross-checks of frame conversions, timestamps, coordinate/map alignment.
4. Mission upload/query in SITL/HIL first, on the real robot after an operating approval.
5. Control tests at standstill/on a bench and in a restricted area, with a supervisor and a physical E-stop; enable only safety-reviewed commands.
6. Log/replay every test and compare cloud telemetry with onboard ground truth.

**Deliverables:** UGV deployment profile, adapter mappings, test report, on-site checklist, recovery guide.

**Exit gate:** stable read-only and media paths; every control change verified by tests/authorization; no regression in the existing Safety Supervisor/CA.

---

### Stage 9: 2D/3D sensors + AI/RL monitoring `[E]`

**Goal:** make the dashboard a research platform, not just a GPS map.

**Work:**

- 2D LaserScan overlay, 3D PointCloud2 visualization with voxel/downsample/ROI.
- Occupancy grids, obstacle overlay, planned/actual paths, local/global frames.
- Object detection boxes/labels/tracks aligned with the camera frame.
- RL diagnostics: active policy, blending weights, candidate actions, safety override, decision events, **shown only when the source logs them for real**.
- Sensor bandwidth control and browser FPS benchmarks.

**Deliverables:** 2D/3D panels, sensor schema extensions, synchronization report, AI overlay integration.

**Exit gate:** 2D/3D data in the right frames and units, without slowing the command path; the AI monitor distinguishes measured/estimated/unavailable data.

---

### Stage 10: USV and UAV support through adapters `[E]`

**Goal:** show the design is not locked to one UGV/PX4 configuration.

**Work:**

- USV simulator/adapter: position, speed, heading, surge/sway/yaw rate, waypoints/modes, safety signals.
- UAV simulator/adapter: altitude references, attitude, flight modes, battery, GPS, camera; review the different safety commands.
- Capability-driven UI: USV- and UAV-specific dashboard panels.
- Remove UGV-only assumptions; test ENU↔NED/body conversions and MAVLink dialect support.
- Compare integration effort: does a new robot type need core service changes?

**Deliverables:** USV/UAV simulator demos, adapter contracts, compatibility matrix.

**Exit gate:** one backend/fleet UI supports simulated UGV + USV + UAV at the same time; a new robot type needs no core schema change for fields already supported.

---

### Stage 11: Recording, replay, analytics & experiment evidence `[E]`

**Goal:** replay missions, correlate camera/telemetry/AI and support research analysis.

**Work:**

- Event recording, telemetry history, file manifests, checksums, source/clock metadata, retention.
- Video recording per session and permission; large files in SeaweedFS/local object storage.
- Timeline replay: map + charts + camera + mission events, never looking live.
- CSV/JSON/MCAP link/report export as needed; exports/downloads audited.
- Timeline sync through timestamps, with time-sync quality and gaps shown.

**Deliverables:** replay UI, recording/export API, retention policy, replay integrity tests.

**Exit gate:** replaying a session reproduces the data/event order exactly and shows data gaps; access to video/logs is correct.

---

### Stage 12: Multi-robot operations & fleet coordination `[E]`

**Goal:** an operator team monitors many robots, with separate control authority per robot.

**Work:**

- Multi-robot fleet map, filters/tags/grouping, camera selection, aggregated alerts.
- Per-robot leases, operator handover, concurrency/race tests.
- Mission assignment, scheduling, group status; inter-robot data sharing through the authenticated server/edge.
- Link-aware QoS, prioritized telemetry, camera stream budgets; no full-HD streaming of every camera by default.
- Load tests with tens/hundreds of simulated robots depending on the target infrastructure, measured rather than promised.

**Deliverables:** fleet operations dashboard, multi-user/multi-robot benchmark, operator handbook.

**Exit gate:** no cross-robot command leakage; the single-controller invariant holds per robot; resources and latency measured by repeatable tests.

---

### Stage 13: Plugin SDK & extensible framework `[E]`

**Goal:** add robots/sensors/AI panels without touching the core.

**Work:**

- Versioned plugin manifest: ID, version, required capabilities, permissions, schema dependencies, UI extensions.
- Robot-side adapter SDK and a frontend extension registry; isolate/proxy untrusted code when needed.
- Config validation, compatibility checks, staged rollout, disable/rollback.
- Example plugins: USV RL panel, UGV LiDAR panel, custom sensor panel.
- Documentation + starter templates + contract tests for third-party integrations.

**Deliverables:** plugin SDKs, manifest schema, 2–3 sample plugins, developer guide.

**Exit gate:** a new plugin deploys without changing the core Go services and cannot exceed its access or run commands beyond its declared permissions.

---

### Stage 14: Production hardening, security, HA & release `[C/E]`

**Goal:** a release that installs, recovers and has convincing test results.

**Work:**

- Threat model review, authorization penetration tests, dependency/license/security scanning.
- Backup/restore drills, upgrade migrations, protocol backward compatibility.
- Chaos/fault injection: NATS outage, DB outage, Internet cut, media loss, clock skew, edge crash, browser crash.
- Performance load/soak tests, defined SLOs, telemetry/video/control isolation.
- Deployment guides for lab, remote and optional K3s; troubleshooting/on-call runbooks.
- UX/accessibility polish; operator and maintainer documentation; release versioning.

**Deliverables:** V1 release tag, architecture docs, security review, benchmark reports, operator handbook, recovery runbooks.

**Exit gate:** security/safety blockers closed or covered by a transparent waiver approved by the responsible person; full deploy/restore/test reproducible; no "ready for autonomous operation" claim without a separate safety assessment.

---

### 13.1 Roadmap dependencies (not a calendar)

```mermaid
flowchart LR
  S0[Stage 0\nRequirements] --> S1[1\nFoundation]
  S1 --> S2[2\nProtocol + Simulator]
  S2 --> S3[3\nFleet + Auth]
  S3 --> S4[4\nTelemetry + Map]
  S3 --> S5[5\nVideo]
  S4 --> S6[6\nMission]
  S6 --> S7[7\nControl + Safety Sim]
  S5 --> S8[8\nPhysical UGV]
  S7 --> S8
  S8 --> S9[9\nSensors + AI]
  S8 --> S10[10\nUSV + UAV]
  S4 --> S11[11\nReplay]
  S10 --> S12[12\nFleet Ops]
  S9 --> S13[13\nPlugin SDK]
  S12 --> S14[14\nProduction]
  S13 --> S14
  S11 --> S14
```

### 13.2 Product milestones

| Milestone | Stages required | Demo |
|---|---|---|
| **M0: Foundation ready** | 0–2 | Containers build, simulated robots connect, protocol tests |
| **M1: Read-only web GCS** | 3–5 | Login, fleet, real-time map/telemetry, self-hosted camera |
| **M2: Missions & safe control in sim** | 6–7 | Mission planning and simulator teleop with authority/fail-safe |
| **M3: Physical UGV pilot** | 8 | Real robot telemetry/video; control only with safety approval |
| **M4: Research GCS** | 9–11 | LiDAR, AI monitor, USV/UAV adapters, replay |
| **M5: Multi-robot platform** | 12–14 | Fleet management, plugin SDK, production readiness |

### 13.3 A workable order for the team

1. Architecture/contract review → ADRs/PRD and the list of test gates.
2. Go service/infrastructure skeleton + CI → independent review of security and operability.
3. A deterministic simulator before any actuator integration.
4. Frontend and data plane in parallel with the video plane once the interface contracts are frozen.
5. Control/safety always reviewed and tested independently before the physical pilot.
6. A stage closes only with code, tests, docs, demo/evidence and its checklist; never "done" just because the UI shows something.

---

## 14. Test matrix and quality criteria

### 14.1 Test levels

| Kind | Goal |
|---|---|
| Unit tests | Validators, converters, lease logic, missions/geofences, authorization, state reducers |
| Contract tests | Protobuf compatibility, Go↔TS codegen, adapter interface |
| Integration tests | Go API/NATS/Postgres/Keycloak/LiveKit connect, reconnect, ACLs |
| End-to-end browser tests | Login, fleet, map, cameras, missions, authorized vs unauthorized controls |
| Simulator tests | Position/commands/missions, dropout/fault injection, deterministic replay |
| SIL/SITL/HIL | PX4/ArduPilot/ROS integration, modes, mission ACKs, failsafes |
| Hardware tests | Only through the gated rollout, with a local operator and an E-stop |
| Load/soak tests | Robot count, telemetry bandwidth, concurrent viewers, memory leaks |
| Security tests | AuthN/AuthZ, NATS ACLs, replay attacks, device revocation, secrets |
| Recovery tests | Restart/restore/backup, network partitions, cloud outage, edge crash |

### 14.2 Invariants that must never break

- A robot never accepts driving commands from two live operator leases at the same time.
- Unauthorized viewers cannot send commands; the admin cannot bypass local safety either.
- A teleop command past its `expires_at` is never applied, whether it arrives late, after a reconnect or through a retry.
- A stale/offline `RobotState` is never shown as live.
- The system never confuses `command delivered` with `actuator applied`.
- Frame conversions are tested; no silent yaw/coordinate sign changes.
- Durable events may be retried, but consumers handle them idempotently.
- An overloaded video plane never costs the edge its local safety control.
- Losing the cloud never makes a robot keep running an old command indefinitely.
- No robot or public endpoint allows uncontrolled wildcard subscribe/publish.

### 14.3 SLOs/KPIs to quantify with benchmarks (no fixed values yet)

- Concurrent robots, concurrent viewers and cameras per robot.
- Telemetry ingest throughput, browser update freshness, P95/P99 drop rates.
- Command one-way/round-trip latency and jitter over LAN vs VPN vs cellular.
- Video glass-to-glass latency, frame rate, freeze ratio, CPU/GPU encoding cost.
- Reconnect recovery time, offline visibility, DB event lag, retention cost.
- 2D/3D rendering FPS under the chosen point budget.

**No "100 robots / 50 ms / zero downtime" promises** without a test workload and a hardware spec.

### 14.4 Definition of Done (every stage)

- [ ] The code runs and has setup instructions.
- [ ] The matching unit/integration/E2E tests PASS; test reports record environment/commit/config.
- [ ] API/schema/ADRs/docs updated.
- [ ] Security/permission/expiry/fault paths checked according to the risk level.
- [ ] A demo or reproducible evidence.
- [ ] Backward compatibility kept; migrations/rollback where needed.
- [ ] The stage exit gate reviewed and signed off in the checklist.

---

## 15. Repository layout, workflow and ADRs

### 15.1 Proposed repository layout (initial idea)

```text
open-robot-gcs/
├── apps/
│   └── web/                        # Next.js frontend
├── services/
│   ├── gateway/                    # Go gateway/BFF
│   ├── fleet/                      # Go
│   ├── mission/                    # Go
│   ├── control/                    # Go
│   ├── telemetry/                  # Go
│   ├── media/                      # Go
│   └── workers/                    # Go event/audit/alerts
├── edge/
│   ├── agent/                      # Go agent
│   └── adapters/
│       ├── simulator/              # Go
│       ├── mavlink/                # Go
│       ├── ros2-bridge/            # Python/C++ local bridge
│       ├── camera/                 # GStreamer/LiveKit
│       └── lidar/                  # ROS bridge & filters
├── packages/
│   ├── proto/                      # Proto source, Buf config
│   ├── sdk-go/                     # Generated Go client/stubs
│   ├── sdk-ts/                     # Generated TypeScript client/stubs
│   └── ui/                         # Shared UI components
├── simulators/
├── infrastructure/
├── docs/
├── tests/
├── .github/workflows/
├── docker-compose.yml
├── .env.example
└── README.md
```

> The implemented layout is simpler (one Go module under `backend/`, `deploy/` for infrastructure, the frontend in its own repository); see the root README.

### 15.2 ADRs to write first

| ADR | Decision |
|---|---|
| ADR-001 | Go as the core services + edge language |
| ADR-002 | Microservice boundaries and data ownership |
| ADR-003 | ConnectRPC/gRPC/Protobuf/Buf |
| ADR-004 | NATS Core vs JetStream usage |
| ADR-005 | Self-hosted LiveKit media |
| ADR-006 | Universal Robot Protocol, coordinate & timestamp conventions |
| ADR-007 | Control lease + command expiry + local safety |
| ADR-008 | Keycloak OIDC + device identity |
| ADR-009 | PostgreSQL/PostGIS + retention/data storage |
| ADR-010 | Self-hosted maps/tiles and attribution |
| ADR-011 | Plugins/compatibility/extension boundaries |
| ADR-012 | Lab vs Internet deployment and TURN/VPN |

### 15.3 Proposed workflow

- Every stage has its own ticket/scope, with tests written before or alongside the implementation.
- Every control/safety change gets a design review + an independent reviewer + regression tests.
- Schemas, command semantics, safety limits and permission boundaries **never change silently**.
- Benchmarks record the commit hash, configuration hash, sample workload and hardware profile.
- No "refactor everything" starts: go by vertical slices, e.g. simulator → backend → stream → map, to have something running early.

---

## 16. Cost and open-source governance

### 16.1 Design commitments

- No mandatory **software license/subscription fees** for the chosen core functions.
- No LiveKit Cloud, managed database, paid map API or paid auth provider as an essential component.
- Instructions to deploy on your own server, working on a LAN without Internet once tile assets/certificates/network are prepared.
- A list of every dependency, license, attribution, map data source and video codec.

### 16.2 Costs that can still occur

- CPU/GPU/RAM/disk, SSD endurance, backup storage.
- Power, switches/network, 4G/5G SIMs, Internet bandwidth, public IP/VPN endpoint, domain.
- Running a TURN relay when WebRTC cannot connect directly.
- The work of security patching, monitoring, backups and infrastructure upkeep.

### 16.3 Licenses to check separately

- NATS, LiveKit, SeaweedFS, MapLibre, Keycloak, PostgreSQL/PostGIS, Valkey.
- The actual GStreamer plugins/codecs, hardware encoder drivers.
- Map data per region; open map software does not mean satellite/map data is always free.
- Third-party licensed software added through plugins.

---

## 17. Risks, open research questions and out of scope

| Level | Risk/decision | Proposed verification |
|---|---|---|
| Critical | Remote teleop without a correct watchdog | Stage 7 simulator fault injection before hardware |
| Critical | Camera delay makes the driver react late | Measure glass-to-glass, stale cutoff, local safety, on-site control |
| Critical | ROS ENU / PX4 NED and body-frame mismatch | Golden conversion tests, HIL trace review |
| High | NATS ACLs too broad | Per-robot credentials, permission tests, mTLS/secure identities |
| High | Old commands replayed after a reconnect | Short expiry + edge validation + no JetStream queue for teleop |
| High | NAT/TURN and cellular bandwidth | Tests on 3 network profiles and camera bitrate modes |
| High | PointCloud2 congesting telemetry | Edge filtering, visualization budgets, isolation |
| High | Camera–telemetry desync | Source timestamps/clock quality + replay gap markers |
| High | PX4/ArduPilot and UGV/USV/UAV differences | Capability matrix and adapter conformance tests |
| Medium | Too many microservices from the start | Incremental extraction, shared infrastructure, load measurements |
| Medium | Database bloat from high-rate telemetry | Retention, partitions, aggregation, object storage |
| Medium | Dynamic plugins opening security holes | Manifest capability permissions + sandbox/signature policy |
| Medium | Unsuitable mapping/data terms | Self-hosted licensed tiles, attribution |
| Medium | A full stack is hard to operate | Compose profiles, runbooks, monitoring, backup drills |

### 17.1 Questions to settle **before real control**

1. Does the operator sit near the robot or operate fully remotely?
2. For each robot: top speed, operating area, local fail-safe mode, interlocks, E-stop.
3. Main network: LAN, Wi-Fi, 4G/5G, VPN; link quality thresholds and the video freshness policy.
4. Who may grant/revoke leases and overrides; the audit retention policy.
5. Allowed commands per vehicle type/firmware/controller version, never based on vague shared mode names.
6. Mandatory evidence for tests/incidents: onboard logs, edge audit, cloud events, video.

### 17.2 Ideas for later

- Swarm control, formation planning, advanced multi-agent coordination.
- An assistant that explains missions from logs and helps operators (advisory only, never driving).
- Predictive maintenance, health anomaly models.
- A full 3D physics digital twin, collaborative SLAM maps.
- An official SDK for third-party robots and a plugin marketplace.
- A native mobile app if the web/PWA is not enough.

---

## 18. Definition of done and kickoff checklist

### 18.1 What "complete Web GCS V1" means

- [ ] A self-hosted website with login, fleet and role-based access.
- [ ] **At least one real robot** connected through an edge agent with its own identity, plus the simulator for tests.
- [ ] Correct telemetry, map, mode, health and stale/offline display.
- [ ] WebRTC camera from the robot through self-hosted LiveKit, no LiveKit Cloud.
- [ ] A planner that stores/validates/uploads missions with clear ACKs, enabled only where supported.
- [ ] Teleoperation, if in scope for V1: through the safety gates/sim/HIL/approved hardware tests; lease, dead-man, expiry, fail-safe, hardware E-stop.
- [ ] ROS 2 + MAVLink adapters or equivalent modules for the pilot robot.
- [ ] Logs, audit, metrics, backups, deployment + recovery instructions.
- [ ] Developer/user docs and reproducible tests.
- [ ] No paid service required by the main software; a public license inventory.
- [ ] The UI distinguishes measured, estimated, stale, simulated and not available.

### 18.2 Kickoff checklist

- [ ] Name the repo/product and write the goal `README.md`.
- [ ] Approve the PRD/MVP, choose the pilot robot and the simulator.
- [ ] Freeze the first `URP v1` (identity/state/capabilities/events; commands only drafted in Stage 2).
- [ ] Create the Go/Next.js/Proto repositories + dev Compose.
- [ ] Build the robot simulator + the first telemetry pipeline.
- [ ] Build one vertical slice: robot moving → NATS → Go backend → stream → MapLibre.
- [ ] Then add Keycloak/fleet/camera; **never start with real-robot teleop**.

### 18.3 Summary

> **Frontend:** Next.js/React/TypeScript + MapLibre + Three.js.  
> **Backend:** Go microservices + ConnectRPC/gRPC + Protobuf/Buf.  
> **Real-time data:** NATS Core; durable events: JetStream.  
> **Video:** GStreamer + self-hosted LiveKit Server + WebRTC.  
> **Edge:** Go agent + MAVLink and ROS 2 bridges + local safety.  
> **Data:** PostgreSQL/PostGIS; SeaweedFS when large file storage is needed.  
> **Security:** Keycloak/OIDC, device credentials, role/lease control, WireGuard/TLS.  
> **Deployment:** Docker Compose → K3s only when justified.  
> **First vertical slice:** simulator → NATS → Go → stream → browser map.  
> **Priority order:** observe safely → plan in sim → control in sim → physical robot → sensors/AI → multi-robot → plugins → production.

---

## 19. References

**Public documentation consulted while planning:**

1. NATS Core concepts: <https://docs.nats.io/learn/core-nats/>
2. NATS JetStream concepts: <https://docs.nats.io/concepts/jetstream>
3. ConnectRPC introduction: <https://connectrpc.com/docs/introduction/>
4. Connect Go getting started: <https://connectrpc.com/docs/go/getting-started/>
5. LiveKit Server OSS and self-hosting: <https://github.com/livekit/livekit>
6. LiveKit robotics video: <https://docs.livekit.io/robotics/media/video/>
7. MapLibre GL JS: <https://maplibre.org/projects/gl-js/>
8. MapLibre ecosystem / Martin: <https://maplibre.org/maplibre-gl-js/>
9. SeaweedFS (Apache-2.0): <https://github.com/seaweedfs/seaweedfs>
10. PX4 Offboard mode and loss-of-control concepts: <https://docs.px4.io/main/en/flight_modes/offboard.html>
11. PostgreSQL: <https://www.postgresql.org/>
12. PostGIS: <https://postgis.net/>
13. Keycloak: <https://www.keycloak.org/>
14. WireGuard: <https://www.wireguard.com/>
15. OpenStreetMap copyright/licensing: <https://www.openstreetmap.org/copyright>

> **Note:** these sources support the technical choices but do not prove every configuration/version is compatible. Pin versions and run proofs of concept from Stage 1 on. The data rates and performance targets in this document are initial test ranges, not confirmed SLAs.

---

### Appendix A: Names and long-term direction

- **Working names:** Open Robot GCS (ORGCS), Web Robotic Control Platform (WRCP), Multi-Robot Mission Control.
- **Philosophy:** a standard protocol + flexible adapters + separate cloud/edge + built-in safety + self-hosted.
- **Long-term result:** one platform for many robotics research projects, from single UGVs/USVs/UAVs to cooperating fleets; AI/RL research plugs in as modules without touching the core backend.

### Appendix B: Per-stage document template

```text
docs/stages/STAGE_XX.md
  - Objective
  - In scope / Out of scope
  - Dependencies
  - Interfaces / Schemas
  - Implementation tasks
  - Test plan / Test evidence
  - Safety/security concerns
  - Demo steps
  - Exit criteria / Approval
  - Open issues / Follow-ups
```

**Conclusion:** finish **milestone by milestone, with evidence**, instead of writing every module at once. The main axis is: **read data → show it live → camera → plan missions → safe control → real robot → AI/sensors → fleet/plugins**. That gives useful demos early, avoids paid cloud dependencies and keeps an architecture that can grow for a long time.
