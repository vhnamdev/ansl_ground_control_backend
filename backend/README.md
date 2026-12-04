# Backend: ANSL Ground Control (Open Robot GCS)

The server side and the edge agent of a **web-based ground control station (GCS)** for several kinds of robots: UGVs (ground vehicles), USVs (surface vessels) and UAVs (aircraft). Open source and fully self-hosted: no paid cloud, it runs on a lab LAN or in the field.

> Design: [`docs/MASTER_PLAN_V1.md`](../docs/MASTER_PLAN_V1.md). Progress: [`docs/stages/STATUS.md`](../docs/stages/STATUS.md). The Next.js frontend is a separate repository (checked out in [`frontend/`](../frontend)).

---

## 1. What it does

An operator opens a browser, signs in, and then:

| Feature | Description | Backend status |
|---|---|:-:|
| **Fleet** | Robot list, online/stale/offline, private fleets with sharing, quarantine | ✅ |
| **Live telemetry** | Position, heading, speed, battery, mode, arm state, GPS, per-component health, streamed to the browser at the rate it needs | ✅ |
| **Self-hosted maps** | OpenStreetMap vector tiles (Martin + PMTiles), works offline | ✅ |
| **Cameras** | WebRTC video through self-hosted LiveKit, short-lived per-camera tokens | ✅ |
| **Missions** | Editing, validation (geofence, per-vehicle limits), immutable versions, upload with checksum ACK, QGroundControl import/export | ✅ |
| **Safe control** | Exclusive lease, TTL, sequence numbers, edge watchdog, STOP always available, every command audited | ✅ on the simulator |
| **Audit and alerts** | Who did what, when, on which robot. Append-only | ✅ |
| **Real PX4 robot** | MAVLink adapter: telemetry, PX4 missions, Mission/AI modes from the web, RC takeover, tuning while disarmed. UGV 201 (Pixhawk 6X) ran its first outdoor mission on 2026-11-21 | 🟡 field testing |
| **Voice / text commands** | Type or speak to the vehicle ("find the red car", "explore", "stop"). Text goes to the coordinator on the NUC (`/ugv/user_text`); replies and mission events show up on the web | ⏳ designed, not built |

Safety rule: **the RC always has the highest priority**. The web never replaces the RC. Any control path to a real robot is enabled only after the gates in [`docs/safety/HAZARD_ANALYSIS.md`](../docs/safety/HAZARD_ANALYSIS.md).

### Architecture at a glance

```text
 Browser ──HTTPS──► Caddy gateway ──► fleet · telemetry · mission · control · media · audit   (Go, ConnectRPC)
    │                                   │            │
    └──WebRTC──► LiveKit                ├─ PostgreSQL + PostGIS (one schema and one role per service)
                                        ├─ SeaweedFS (S3: files, recordings, logs)
                                        └─ NATS (TLS) ──► orgcs-edge on the robot ──► PX4 / ROS 2 / simulator
 Monitoring: Prometheus · Grafana · Loki (logs) · Tempo (traces)
```

- **Six Go services** share one `orgcs` binary. They run either one container per service or all in one process for development.
- The **edge agent** `orgcs-edge` runs on the robot's computer. It dials out to NATS and re-checks every command (Guard + watchdog).
- Three separate data flows:
  - telemetry: NATS Core, then a stream to the browser;
  - video: LiveKit, never through the backend;
  - control: lease + TTL + sequence.

Details: [`docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md).

---

## 2. Quick start

Requirements: Docker + Docker Compose v2.24 or newer, `make`, `openssl`, `python3`. For backend work: Go ≥ 1.26 (e.g. in `~/.local/go`). `buf` is only needed when changing `.proto` files.

```bash
make up        # first run: creates .env (dev passwords) and TLS certificates, builds, starts everything
make smoke     # end-to-end check through the gateway with a real Keycloak token (fleet, telemetry, lease+STOP, camera, mission)
make tiles     # (once) download the self-hosted map for the lab area
```

`make up` starts the infrastructure, the 6 services, the gateway, 5 simulated robots with simulated cameras, and monitoring. On a small machine skip monitoring: `make up PROFILES="app sim"`.

| Address | Service | Login |
|---|---|---|
| `http://localhost:8080` | **API gateway**, the frontend talks to this | Keycloak token |
| `http://localhost:8180` | Keycloak (realm `orgcs`, client `orgcs-web`) | see below |
| `http://localhost:3001` | **Grafana**: "ORGCS Overview" dashboard, logs, traces | `admin` / `GRAFANA_ADMIN_PASSWORD` |
| `http://localhost:9090` | Prometheus (metrics, alert rules) | |
| `ws://localhost:7880` | LiveKit (video) | token from MediaService |
| `localhost:4222` | NATS, robots connect here (TLS) | per-robot nkey |
| `localhost:8333` | SeaweedFS S3 API | `ORGCS_S3_ACCESS_KEY` |
| `http://localhost:8222` | NATS monitoring | |

Grafana, Prometheus and S3 listen on `127.0.0.1` only.

Dev accounts (password `dev-password`): `admin`, `member1`, `member2`, `viewer1`.

Trying the API:

```bash
T=$(curl -s localhost:8180/realms/orgcs/protocol/openid-connect/token -d grant_type=password \
  -d client_id=orgcs-web -d username=member1 -d password=dev-password | python3 -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
curl -s -X POST localhost:8080/orgcs.api.v1.FleetService/ListRobots \
  -H "Authorization: Bearer $T" -H 'Content-Type: application/json' -d '{}'
```

### Running the services on the host (handy while editing code)

```bash
make infra                 # NATS, PostGIS, Keycloak, LiveKit, SeaweedFS in Docker
make run-backend-devauth   # 6 services in one process, accepts "Bearer dev:<user>" (no Keycloak needed)
make run-sim               # 5 simulated robots (another terminal)
curl -X POST localhost:8080/orgcs.api.v1.FleetService/ListRobots \
  -H 'Authorization: Bearer dev:member1' -H 'Content-Type: application/json' -d '{}'
```

`make run-backend` is the same with real Keycloak. `dev:<user>` tokens are **hard-blocked** when `ORGCS_ENV=production`.

---

## 3. Commands

`make help` lists everything. The usual ones:

| Group | Command | What it does |
|---|---|---|
| Docker stack | `make up` / `make down` / `make ps` / `make logs` | Start, stop (keeps data), status, logs |
| | `make obs` | Monitoring only |
| | `make smoke` | End-to-end check through the gateway |
| Tests | `make test` / `make test-race` | Unit tests (with the race detector) |
| | `make test-integration` | End to end with real NATS, PostGIS, SeaweedFS |
| | `make stress` | Load and correctness under load (see `docs/TESTING.md`) |
| | `make lint` / `make fmt` / `make cover` | vet + gofmt, format, coverage |
| Build | `make build` | `backend/bin/orgcs` and `backend/bin/orgcs-edge` |
| | `make images` | Docker images `orgcs/server`, `orgcs/edge` |
| Contracts | `make proto` / `make proto-ts` | Regenerate Go / TypeScript code from `proto/` |
| Security | `make certs` / `make certs-renew` | Private CA + NATS certificate / reissue it |
| | `make nats-users` | Regenerate `deploy/nats/auth.conf` |
| Production | `make prod-up` / `make prod-down` / `make prod-ps` | Production stack (section 7) |
| Maps | `make tiles` | Download the offline map bundle |

Scripts in `scripts/`:

| Script | What it does |
|---|---|
| `enroll-robot.sh <id> --vehicle ugv ...` | Registers a real robot as the member who owns it, issues its nkey and config bundle |
| `revoke-robot.sh <id> "reason"` | Quarantines a robot, removes its credentials, disconnects it at once |
| `gen-secrets.sh [--production ...]` | Writes `.env` with random passwords/keys |
| `gen-certs.sh` | Private CA + TLS certificate for NATS (through `make certs`) |
| `field-probe.sh` | Runs **on the robot**, outdoors without a GCS: records PX4 logs + test markers and packs them up |
| `smoke.sh` | Gateway check (through `make smoke`) |

---

## 4. Configuration, API keys and passwords

Everything is configured through `ORGCS_*` environment variables. The fully commented template is [`.env.example`](../.env.example). `make up` copies it to `.env` with **dev passwords**.

**Before sharing the setup (lab, field), generate fresh secrets:**

```bash
make down
scripts/gen-secrets.sh --force     # every password/secret/key: random, 32–40 characters
docker volume rm orgcs_pg-data orgcs_grafana-data   # these two volumes keep the old passwords from the first init (DATA LOSS: back up first)
make up
```

| Variable | Used for | Read by |
|---|---|---|
| `POSTGRES_PASSWORD`, `ORGCS_DB_<SERVICE>_PASSWORD` | Superuser and each service's own role (fleet, telemetry, mission, control, audit) | Postgres, services |
| `ORGCS_DB_MONITOR_PASSWORD` | Read-only statistics role for `postgres-exporter` | Postgres, exporter |
| `ORGCS_NATS_<SERVICE>_PASSWORD` | Least-privilege NATS user per service in Docker | NATS, services |
| `ORGCS_NATS_SERVICE_PASSWORD` | Combined NATS user (`orgcs-svc`) for `orgcs all` on dev machines and the integration tests | NATS |
| `ORGCS_LIVEKIT_API_KEY` / `_SECRET` | Signing camera tokens (viewer/publisher) | LiveKit, media |
| `LIVEKIT_NODE_IP` | IP LiveKit advertises for media (LAN or VPN IP when robots publish video) | LiveKit |
| `ORGCS_S3_ACCESS_KEY` / `_SECRET_KEY` | SeaweedFS object storage | SeaweedFS, services |
| `KC_BOOTSTRAP_ADMIN_*` | Keycloak administrator (master realm) | Keycloak |
| `GRAFANA_ADMIN_PASSWORD` | Grafana login | Grafana |
| `ORGCS_RATE_LIMIT_RPS` / `_BURST` / `_MAX_INFLIGHT` | Per-**client-IP** limits (default 50 req/s, burst 100, 64 concurrent requests) | every service |
| `ORGCS_TLS_SANS` | Names and IPs robots use to reach NATS, written into the certificate (e.g. `IP:192.168.0.15`) | `make certs` |
| `ORGCS_NATS_ALLOW_PLAINTEXT` | `true` in dev or during a migration, `false` in production (TLS required) | NATS |

Robot credentials are **not in `.env`**. Each robot has its own nkey issued by `enroll-robot.sh` (section 5). `.env`, `deploy/certs/`, `deploy/robots/` and `deploy/nats/robots.local` are gitignored: never commit them.

---

## 5. Robots

### Simulated robots

`make up` (or `make run-sim`) runs 5 robots: `ugv-001`, `ugv-002`, `usv-001`, `uav-001`, `ugv-101`, with simulated cameras and configurable faults: GPS loss, latency, packet loss. Defined in `deploy/seed/sim-fleet.json`.

### Real robots

```bash
ORGCS_USER=member1 ORGCS_PASSWORD=... \
scripts/enroll-robot.sh ugv-201 --vehicle ugv --name "UGV 201 (PX4)" --model px4-rover \
  --nats-url tls://<GCS-IP>:4222 \
  --mavlink 'serial:///dev/serial/by-id/usb-Auterion_PX4_FMU_v6X.x_0-if00'
```

The script:
1. Registers the robot (audited); the member running it becomes the owner.
2. Generates an **nkey**: the server keeps only the public key, the seed stays on the robot.
3. Needs no NATS reload: robots are admitted through auth callout.
4. Writes the bundle `deploy/robots/{ugv-201.env, ugv-201.nk, nats-ca.pem}` and prints the install commands for the robot.

On the robot the agent runs as a systemd service ([`deploy/edge/orgcs-edge.service`](../deploy/edge/orgcs-edge.service)). Full guides:
- [`docs/runbooks/ENROLL_ROBOT.md`](../docs/runbooks/ENROLL_ROBOT.md)
- [`docs/runbooks/FIRST_PX4_UGV.md`](../docs/runbooks/FIRST_PX4_UGV.md)
- [`docs/runbooks/CAMERAS.md`](../docs/runbooks/CAMERAS.md)

```bash
orgcs-edge run                       # reads its configuration from /etc/orgcs/edge.env
orgcs-edge probe --mavlink-endpoint serial:///dev/ttyACM0   # record PX4 logs without a GCS
orgcs-edge keygen /path/robot.nk     # generate an nkey (enroll-robot.sh calls this)
```

**UGV 201** (Intel NUC + Pixhawk 6X + PX4 over USB, USB camera):
- nkey through auth callout over TLS 1.3; Tailscale when the NUC is on 4G.
- Mission control enabled (`ORGCS_EDGE_MAVLINK_CONTROL=mission`): Mission/AI chosen on the web, RC manual takes over.
- Front camera published with `orgcs-camera`.

---

## 6. Monitoring, logs, traces

Open Grafana at `http://localhost:3001`. The **ORGCS Overview** dashboard shows:
- which components are up;
- robots online;
- open leases;
- RPC/s, p95 latency, errors by code;
- rate-limited requests;
- frames refused from robots;
- control commands;
- NATS, Postgres, CPU/RAM;
- warn/error logs.

- **Logs** (Loki): every container ships its logs automatically. In Grafana Explore pick Loki, e.g. `{service="control", level="ERROR"}`.
- **Traces** (Tempo):
  - every API call is a trace;
  - logs with a `trace_id` link to their trace and back;
  - the sampling ratio is `OTEL_TRACES_SAMPLER_ARG`.
- **Alerts** (Prometheus): 10 rules covering dead components, API error rate, slow API, rate limiting, robots sending bad frames, failing control commands, NATS slow consumers, Postgres. No notification channel yet (Telegram/email). See [`docs/runbooks/OBSERVABILITY.md`](../docs/runbooks/OBSERVABILITY.md).

---

## 7. Security and production

In place:
- **Per-IP rate limits** in every service. Only the gateway may set the real IP through `X-Forwarded-For`, so clients cannot spoof it.
- Request bodies up to 4 MiB (services) and 8 MB (gateway).
- **NATS TLS** with a private CA.
- **One least-privilege NATS user per service**. For example the media service cannot send robot control commands (verified).
- **Robots use nkeys** admitted through auth callout.
- One Postgres role per service.
- Short-lived camera tokens.
- A production process **refuses to start** with dev passwords, NATS without TLS, or CORS set to `localhost`/`*`.

Production with a domain and automatic HTTPS:

```bash
scripts/gen-secrets.sh --production --domain gcs.example.org --auth-domain auth.example.org
make prod-up
```

The production setup:
- Automatic HTTPS (Let's Encrypt).
- Keycloak in production mode, no dev users, forced password change and 2FA for the admin.
- NATS requires TLS.
- Only ports 80/443, 4222 and LiveKit's media ports are open.

Tried on this machine with `*.localhost`. See [`docs/runbooks/PRODUCTION.md`](../docs/runbooks/PRODUCTION.md) and [`docs/SECURITY.md`](../docs/SECURITY.md).

---

## 8. Backend layout

```text
backend/
├── cmd/
│   ├── orgcs/            # server: `orgcs all | fleet | telemetry | mission | control | media | audit`
│   ├── orgcs-edge/       # edge agent: `run | sim | probe | keygen | version`
│   ├── orgcs-camera/     # H.264 → LiveKit publisher for robots without the GStreamer plugin
│   └── fake-px4/         # fake PX4 for exercising the MAVLink adapter without hardware
├── gen/                  # code generated from proto/ (committed, never edited by hand)
├── internal/
│   ├── app/              # wiring: NATS, HTTP server, interceptors, object store
│   ├── services/         # fleet · telemetry · mission · control · media · audit · users
│   ├── platform/         # config, auth/RBAC, server, ratelimit, tracing, metrics,
│   │                     # natsx, objstore, database, auditlog, pubsub, logging, keycloak
│   ├── edge/             # agent (Guard, watchdog) + adapters: simulator, mavlink (PX4), ros2
│   ├── urp/              # Universal Robot Protocol: subjects, validation, checksums, frames
│   ├── geo/              # geometry, geofences
│   └── fleetview/        # shared registry read model (NATS KV)
├── test/integration/     # end to end: every service + NATS + PostGIS + SeaweedFS + simulated robots
├── test/stress/          # load and correctness under load
└── Dockerfile            # `server` and `edge` targets
```

Adding a service or an RPC: [`docs/runbooks/LOCAL_DEV.md`](../docs/runbooks/LOCAL_DEV.md). API reference: [`docs/API.md`](../docs/API.md).

---

## 9. Common problems

| Symptom | Fix |
|---|---|
| `make up` reports an `unhealthy` container | `docker logs orgcs-<service>-1`. Usually `.env` lacks a new variable: compare it with `.env.example` |
| The API returns `resource_exhausted` (HTTP 429) | Per-IP rate limit. Raise `ORGCS_RATE_LIMIT_*` if it is real usage |
| A robot never shows up (`NEVER_SEEN`) | Check `docker logs orgcs-nats-1`: `Authorization Violation` means bad credentials (enroll again); a TLS error means `ORGCS_NATS_CA_FILE` is missing or the IP is not in `ORGCS_TLS_SANS` (`make certs-renew`) |
| `config reload not supported for AuthCallout` | NATS cannot hot-reload auth callout changes; restart NATS (the scripts and `make up` do it) |
| Empty Grafana | `make obs`, then check the targets at `http://localhost:9090/targets` |
| `unauthenticated: ... issuer` | `ORGCS_OIDC_ISSUER` must match the exact URL the browser uses to sign in to Keycloak |

More: [`docs/runbooks/OPERATIONS.md`](../docs/runbooks/OPERATIONS.md).
