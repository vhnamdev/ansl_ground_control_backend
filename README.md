# ANSL Ground Control: Open Robot GCS

A **web-based Ground Control Station** for fleets of robots (UGV / USV / UAV): live telemetry, maps, WebRTC cameras, mission planning and execution, and remote control guarded by an **exclusive lease plus a safety watchdog on the edge**. Everything is open source and self-hosted, with no paid SaaS dependency.

> Original design: [`docs/MASTER_PLAN_V1.md`](docs/MASTER_PLAN_V1.md). Progress by stage: [`docs/stages/STATUS.md`](docs/stages/STATUS.md).

| Part | Status |
|---|---|
| **Backend** (Go microservices, contracts, edge agent, simulator, infrastructure) | ✅ Runs end to end, tested (milestones M0–M2 on the simulator) |
| **Frontend** (Next.js) | Separate repository: `ansl_ground_control_frontend` (checked out in `frontend/`) |
| **Real PX4 robot** (MAVLink adapter) | 🟡 Telemetry, PX4 missions and Mission/AI modes on ugv-201, gated by the [hazard analysis](docs/safety/HAZARD_ANALYSIS.md); see the [runbook](docs/runbooks/FIRST_PX4_UGV.md). ROS 2 is still a skeleton |
| **Operations** | Per-IP rate limits, NATS TLS + nkeys, per-service NATS users, Grafana/Prometheus/Loki/Tempo, S3 object storage, HTTPS production overlay. **Commands and backend overview: [`backend/README.md`](backend/README.md)** |

---

## Architecture at a glance

```text
            Browser (Next.js, frontend/)
     ConnectRPC/HTTP (JSON|proto)    WebRTC (video)
                │                         │
         Caddy gateway :8080        LiveKit SFU :7880
                │  (routes by service)          ▲
   ┌────────┬───┴──────┬─────────┬────────┬────────┐  │ publish (one token per camera)
 fleet  telemetry  mission   control   media   audit │
   │        │         │         │        │        │  │
   └────────┴── NATS Core (live) + JetStream (events/audit) ──┐
   │        │         │         │                 │           │ one credential per robot,
   └─ PostgreSQL + PostGIS (one schema + one role per service) ┘│ ACL by robot_id
                                                               ▼
                                       orgcs-edge (Edge Agent: Guard + Watchdog)
                                            └─ adapter: simulator | mavlink | ros2
```

Three separate data planes: **telemetry** (NATS Core, throttled stream to the browser), **media** (camera → LiveKit → WebRTC, never through the backend) and **control** (lease + TTL + sequence; the edge re-checks every command). Details: [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).

## Quick start

Requirements: Docker and Docker Compose. For backend development: Go ≥ 1.26, and `buf` if you change `.proto` files.

```bash
make up                       # creates .env (dev passwords) + TLS certs; infra + 6 services + gateway
                              # + 5 simulated robots + simulated cameras + monitoring
scripts/gen-secrets.sh --force   # before sharing the setup: replace every dev password (backend/README.md §4)
make tiles                    # (once) download the self-hosted map for the lab area
make smoke                    # check through the gateway with a real Keycloak token
```

| Address | Service |
|---|---|
| `http://localhost:8080` | API gateway (ConnectRPC), the frontend talks to this |
| `http://localhost:8180` | Keycloak (realm `orgcs`, client `orgcs-web`) |
| `http://localhost:8080/map/style/light.json` | Self-hosted map style (`dark.json` for dark mode), see the [runbook](docs/runbooks/MAPS.md) |
| `ws://localhost:7880` | LiveKit (video) |
| `http://localhost:3001` | Grafana: dashboards, logs, traces (`admin` / `GRAFANA_ADMIN_PASSWORD`) |
| `http://localhost:9090` | Prometheus (metrics, alerts) |
| `localhost:4222` | NATS (robots connect here, TLS) · `http://localhost:8222` monitoring |
| `localhost:8333` | S3 object storage (SeaweedFS) |

Dev accounts (password `dev-password`): `admin`, `member1`, `member2`, `viewer1`.

**Run the backend locally without Keycloak** (handy for frontend work):

```bash
make infra                   # NATS, PostGIS, Keycloak, LiveKit, SeaweedFS
make run-backend-devauth     # every service in one process, accepts "dev:<user>" tokens
make run-sim                 # 5 simulated robots (in another terminal)
curl -X POST localhost:8080/orgcs.api.v1.FleetService/ListRobots \
  -H 'Authorization: Bearer dev:member1' -H 'Content-Type: application/json' -d '{}'
```

## Layout

```text
.
├── proto/                    # Data contracts (single source of truth)
│   ├── orgcs/urp/v1/         #   Universal Robot Protocol: robot <-> server
│   └── orgcs/api/v1/         #   Browser API (Connect services)
├── backend/                  # Go module
│   ├── cmd/orgcs/            #   server binary: `orgcs all | fleet | telemetry | ...`
│   ├── cmd/orgcs-edge/       #   edge agent binary: `orgcs-edge sim | run`
│   ├── cmd/orgcs-camera/     #   H.264 camera publisher for robots (LiveKit)
│   ├── gen/                  #   code generated from proto (committed)
│   ├── internal/
│   │   ├── app/              #   shared wiring (deps, module registry)
│   │   ├── platform/         #   config, auth/RBAC, server, database, natsx, auditlog, metrics...
│   │   ├── services/         #   fleet · telemetry · mission · control · media · audit · users
│   │   ├── edge/             #   agent (Guard, watchdog) + adapters (simulator, mavlink, ros2)
│   │   ├── urp/              #   validation, ENU/NED frames, checksums, NATS subjects
│   │   ├── geo/              #   spherical geometry, polygons/geofences
│   │   └── fleetview/        #   registry read model (NATS KV) for the other services
│   ├── test/integration/     #   end-to-end tests (services + NATS + PostGIS + simulated robots)
│   └── Dockerfile            #   `server` and `edge` targets
├── frontend/                 # Next.js app (separate repository) + src/gen (generated TS client)
├── deploy/                   # compose (+ production overlay), nats (TLS, per-robot and per-service ACLs),
│                             # postgres init, keycloak realm, livekit, caddy, seaweedfs,
│                             # observability (prometheus, grafana, loki, tempo, alloy), robot seed
├── docs/                     # architecture, safety, security, API, ADRs, runbooks, testing
├── scripts/                  # smoke test, robot enroll/revoke, secrets, certificates, field probe
└── Makefile                  # `make help`
```

## Everyday commands

```bash
make help               # list every target
make test               # unit tests
make test-race          # unit tests with the race detector
make test-integration   # end to end against real NATS + PostGIS
make lint               # go vet + gofmt
make proto              # lint + regenerate the Go code from proto
make proto-ts           # regenerate the TypeScript client for the frontend
make logs / make down
```

## Documentation

| Document | Contents |
|---|---|
| [`docs/API.md`](docs/API.md) | API reference: every RPC, required permissions, error codes |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | Architecture, data ownership, data flows |
| [`docs/SAFETY_BOUNDARY.md`](docs/SAFETY_BOUNDARY.md) | Control safety contract (lease, TTL, watchdog, STOP) |
| [`docs/SECURITY.md`](docs/SECURITY.md) | Threat model, authorization, known limits |
| [`docs/protocols/URP_V1.md`](docs/protocols/URP_V1.md) | Universal Robot Protocol v1 |
| [`docs/TESTING.md`](docs/TESTING.md) | Test strategy and exit-gate evidence |
| [`docs/adr/`](docs/adr) | Architecture Decision Records 001–012 |
| [`backend/README.md`](backend/README.md) | **Backend**: product overview, every command, configuration and API keys |
| [`docs/runbooks/`](docs/runbooks) | Local development, robot enrollment, first PX4 UGV, cameras, maps, operations, monitoring, object storage, production |
| [`docs/safety/`](docs/safety) | Per-robot hazard analysis and stage gates (Stage 8) |

## Dependency licenses

The core components are all self-hostable open source: NATS (Apache-2.0), PostgreSQL (PostgreSQL License), PostGIS (GPL-2.0, run as a separate service), Keycloak (Apache-2.0), LiveKit server (Apache-2.0), Caddy (Apache-2.0), Martin (Apache-2.0/MIT), ConnectRPC/protobuf-go (Apache-2.0/BSD-3), pgx (MIT). Check the licenses again for every release. Map data is OpenStreetMap (ODbL) through Protomaps, so the "© OpenStreetMap" attribution must be shown.
