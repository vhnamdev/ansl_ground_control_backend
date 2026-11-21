# ANSL Ground Control — Open Robot GCS

Nền tảng **Ground Control Station chạy trên web** cho nhiều robot (UGV / USV / UAV): giám sát telemetry realtime, bản đồ, camera WebRTC, lập và chạy mission, điều khiển từ xa có **lease độc quyền + watchdog an toàn ở edge**. Toàn bộ là mã nguồn mở, tự host, không phụ thuộc dịch vụ SaaS trả phí.

> Thiết kế gốc: [`docs/MASTER_PLAN_V1.md`](docs/MASTER_PLAN_V1.md). Tiến độ theo stage: [`docs/stages/STATUS.md`](docs/stages/STATUS.md).

| Phần | Trạng thái |
|---|---|
| **Backend** (Go microservices, contracts, edge agent, simulator, hạ tầng) | ✅ Chạy end-to-end, có test (milestone M0–M2, chạy trên simulator) |
| **Frontend** (Next.js) | ⏳ Do team frontend phát triển. Xem [`frontend/README.md`](frontend/README.md) |
| **Robot thật PX4** (adapter MAVLink) | 🟡 Chỉ đọc telemetry, chưa điều khiển ([hazard analysis](docs/safety/HAZARD_ANALYSIS.md), [runbook](docs/runbooks/FIRST_PX4_UGV.md)). ROS 2 mới là skeleton |
| **Vận hành** | Rate limit theo IP, NATS TLS + nkey, user NATS theo service, Grafana/Prometheus/Loki/Tempo, object storage S3, overlay production HTTPS. **Lệnh chạy và mô tả backend: [`backend/README.md`](backend/README.md)** |

---

## Kiến trúc tóm tắt

```text
            Browser (Next.js — frontend/)
     ConnectRPC/HTTP (JSON|proto)    WebRTC (video)
                │                         │
         Caddy gateway :8080        LiveKit SFU :7880
                │  (định tuyến theo service)    ▲
   ┌────────┬───┴──────┬─────────┬────────┬────────┐  │ publish (token theo camera)
 fleet  telemetry  mission   control   media   audit │
   │        │         │         │        │        │  │
   └────────┴── NATS Core (live) + JetStream (events/audit) ──┐
   │        │         │         │                 │           │ mỗi robot 1 credential,
   └─ PostgreSQL + PostGIS (mỗi service 1 schema + 1 role) ─┘   │ ACL theo robot_id
                                                               ▼
                                       orgcs-edge (Edge Agent: Guard + Watchdog)
                                            └─ adapter: simulator | mavlink | ros2
```

Ba data plane tách biệt (plan §5.2): **telemetry** (NATS Core → stream throttle tới browser), **media** (camera → LiveKit → WebRTC, không đi qua backend), **control** (lease + TTL + sequence; edge kiểm tra lại mọi lệnh). Chi tiết: [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).

## Chạy nhanh

Yêu cầu: Docker + Docker Compose. Để phát triển backend: Go ≥ 1.26 và `buf` (chỉ khi sửa `.proto`).

```bash
make up                       # tự tạo .env (mật khẩu dev) + chứng chỉ TLS; hạ tầng + 6 service + gateway
                              # + 5 robot giả lập + camera giả lập + giám sát
scripts/gen-secrets.sh --force   # trước khi dùng chung: thay mọi mật khẩu dev (xem backend/README.md §4)
make tiles                    # (một lần) tải bản đồ tự host cho vùng lab
make smoke                    # kiểm tra qua gateway bằng token Keycloak thật
```

| Địa chỉ | Dịch vụ |
|---|---|
| `http://localhost:8080` | API gateway (ConnectRPC) — frontend gọi vào đây |
| `http://localhost:8180` | Keycloak (realm `orgcs`, client `orgcs-web`) |
| `http://localhost:8080/map/style/light.json` | Style bản đồ tự host (`dark.json` cho nền tối), xem [runbook](docs/runbooks/MAPS.md) |
| `ws://localhost:7880` | LiveKit (video) |
| `http://localhost:3001` | Grafana: dashboard, log, trace (`admin` / `GRAFANA_ADMIN_PASSWORD`) |
| `http://localhost:9090` | Prometheus (metric, alert) |
| `localhost:4222` | NATS (robot kết nối, TLS) · `http://localhost:8222` monitoring |
| `localhost:8333` | Object storage S3 (SeaweedFS) |

Tài khoản dev (mật khẩu `dev-password`): `viewer`, `researcher`, `operator`, `operator2`, `maintainer`, `admin` (nhóm `lab-a`) và `outsider` (nhóm `lab-b`, dùng để kiểm tra cách ly robot).

**Chạy backend trên máy (không cần Keycloak)** — tiện cho frontend dev:

```bash
make infra                   # NATS, PostGIS, Keycloak, LiveKit, SeaweedFS
make run-backend-devauth     # mọi service trong 1 process, nhận token "dev:<user>"
make run-sim                 # 5 robot giả lập (terminal khác)
curl -X POST localhost:8080/orgcs.api.v1.FleetService/ListRobots \
  -H 'Authorization: Bearer dev:operator' -H 'Content-Type: application/json' -d '{}'
```

## Cấu trúc thư mục

```text
.
├── proto/                    # Hợp đồng dữ liệu (nguồn sự thật duy nhất)
│   ├── orgcs/urp/v1/         #   Universal Robot Protocol: robot <-> server
│   └── orgcs/api/v1/         #   API cho browser (7 Connect service)
├── backend/                  # Go module
│   ├── cmd/orgcs/            #   binary server: `orgcs all | fleet | telemetry | ...`
│   ├── cmd/orgcs-edge/       #   binary edge agent: `orgcs-edge sim | run`
│   ├── gen/                  #   code sinh từ proto (commit sẵn)
│   ├── internal/
│   │   ├── app/              #   wiring dùng chung (deps, module registry)
│   │   ├── platform/         #   config, auth/RBAC, server, database, natsx, auditlog, metrics...
│   │   ├── services/         #   fleet · telemetry · mission · control · media · audit
│   │   ├── edge/             #   agent (Guard, watchdog) + adapters (simulator, mavlink, ros2)
│   │   ├── urp/              #   validation, frame ENU/NED, checksum, subject NATS
│   │   ├── geo/              #   hình học cầu, polygon/geofence
│   │   └── fleetview/        #   read-model registry (NATS KV) cho các service khác
│   ├── test/integration/     #   test end-to-end (service + NATS + PostGIS + robot giả lập)
│   └── Dockerfile            #   target `server` và `edge`
├── frontend/                 # Next.js app (team frontend) + src/gen (TS client đã sinh)
├── deploy/                   # compose (+ overlay production), nats (TLS, ACL theo robot và service),
│                             # postgres init, keycloak realm, livekit, caddy, seaweedfs,
│                             # observability (prometheus, grafana, loki, tempo, alloy), seed robot
├── docs/                     # kiến trúc, an toàn, bảo mật, API, ADR, runbook, test
├── scripts/                  # smoke test, enroll/revoke robot, sinh secret, chứng chỉ, field probe
└── Makefile                  # `make help`
```

## Lệnh thường dùng

```bash
make help               # liệt kê mọi lệnh
make test               # unit test
make test-race          # unit test + race detector
make test-integration   # end-to-end với NATS + PostGIS thật
make lint               # go vet + gofmt
make proto              # lint + sinh lại Go code từ proto
make proto-ts           # sinh lại TypeScript client cho frontend
make logs / make down
```

## Tài liệu

| Tài liệu | Nội dung |
|---|---|
| [`frontend/README.md`](frontend/README.md) | **Hướng dẫn cho frontend**: auth, gọi API, stream, quy tắc UI |
| [`docs/API.md`](docs/API.md) | Tham chiếu API: mọi RPC, quyền cần có, mã lỗi |
| [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) | Kiến trúc, ownership dữ liệu, luồng dữ liệu |
| [`docs/SAFETY_BOUNDARY.md`](docs/SAFETY_BOUNDARY.md) | Hợp đồng an toàn điều khiển (lease, TTL, watchdog, STOP) |
| [`docs/SECURITY.md`](docs/SECURITY.md) | Threat model, phân quyền, giới hạn đã biết |
| [`docs/protocols/URP_V1.md`](docs/protocols/URP_V1.md) | Universal Robot Protocol v1 |
| [`docs/TESTING.md`](docs/TESTING.md) | Chiến lược test và bằng chứng exit gate |
| [`docs/adr/`](docs/adr) | Architecture Decision Records 001–012 |
| [`backend/README.md`](backend/README.md) | **Backend**: mô tả sản phẩm, mọi lệnh chạy, cấu hình và API key |
| [`docs/runbooks/`](docs/runbooks) | Phát triển local, enroll robot, lần đầu nối UGV PX4, camera, bản đồ, vận hành, giám sát, object storage, production |
| [`docs/safety/`](docs/safety) | Hazard analysis theo robot và cổng chuyển giai đoạn (Stage 8) |

## Giấy phép phụ thuộc

Các thành phần lõi đều là phần mềm mã nguồn mở có thể tự host: NATS (Apache-2.0), PostgreSQL (PostgreSQL License), PostGIS (GPL-2.0, chạy như service riêng), Keycloak (Apache-2.0), LiveKit server (Apache-2.0), Caddy (Apache-2.0), Martin (Apache-2.0/MIT), ConnectRPC/protobuf-go (Apache-2.0/BSD-3), pgx (MIT). Bạn vẫn cần kiểm tra license mỗi khi phát hành (plan §16.3), Dữ liệu bản đồ là OpenStreetMap (ODbL) qua Protomaps, nên phải hiển thị attribution "© OpenStreetMap".
