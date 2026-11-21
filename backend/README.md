# Backend: ANSL Ground Control (Open Robot GCS)

Phần server và edge agent của một **trạm điều khiển mặt đất (GCS) chạy trên web** cho nhiều loại robot: UGV (xe mặt đất), USV (tàu mặt nước), UAV (máy bay). Mã nguồn mở, tự host hoàn toàn: không cần cloud trả phí, chạy được trong mạng LAN của lab hoặc ngoài thực địa.

> Tài liệu gốc: [`docs/MASTER_PLAN_V1.md`](../docs/MASTER_PLAN_V1.md). Tiến độ: [`docs/stages/STATUS.md`](../docs/stages/STATUS.md). Frontend (Next.js) nằm ở [`frontend/`](../frontend), team frontend phụ trách.

---

## 1. Sản phẩm làm gì

Người vận hành mở trình duyệt, đăng nhập, rồi:

| Tính năng | Mô tả | Trạng thái backend |
|---|---|:-:|
| **Fleet** | Danh sách robot, online/stale/offline, nhóm quyền theo lab, cách ly (quarantine) robot | ✅ |
| **Telemetry realtime** | Vị trí, hướng, tốc độ, pin, mode, arm, GPS, sức khỏe từng thành phần. Stream tới browser, đã hạ nhịp theo nhu cầu | ✅ |
| **Bản đồ tự host** | Vector tiles OpenStreetMap (Martin + PMTiles), chạy offline | ✅ |
| **Camera** | Video WebRTC qua LiveKit tự host, token ngắn hạn theo từng camera | ✅ (chờ player frontend) |
| **Mission** | Soạn, kiểm tra (geofence, giới hạn theo loại xe), phiên bản bất biến, upload có checksum ACK, import/export QGroundControl | ✅ |
| **Điều khiển an toàn** | Lease độc quyền, TTL, sequence, watchdog ở edge, STOP luôn sẵn sàng, mọi lệnh có audit | ✅ trên simulator |
| **Audit và alert** | Ai làm gì, lúc nào, trên robot nào. Lưu append-only | ✅ |
| **Robot thật PX4** | Adapter MAVLink **chỉ đọc**. Xe UGV 201 (Pixhawk 6X) đã chạy qua radio SiK | 🟡 chỉ đọc |
| **Lệnh bằng giọng nói / chữ** | Gõ hoặc nói với xe ("tìm xe đỏ", "explore", "dừng lại"). Câu lệnh đi tới coordinator trên NUC (`/ugv/user_text`). Câu trả lời và sự kiện mission hiện lên web | ⏳ đã có thiết kế, chưa làm |

Nguyên tắc an toàn: **RC luôn ưu tiên cao nhất**. Web không bao giờ thay RC. Mọi đường điều khiển robot thật chỉ được bật sau khi qua các cổng trong [`docs/safety/HAZARD_ANALYSIS.md`](../docs/safety/HAZARD_ANALYSIS.md).

### Kiến trúc tóm tắt

```text
 Browser ──HTTPS──► Caddy gateway ──► fleet · telemetry · mission · control · media · audit   (Go, ConnectRPC)
    │                                   │            │
    └──WebRTC──► LiveKit                ├─ PostgreSQL + PostGIS (mỗi service 1 schema, 1 role)
                                        ├─ SeaweedFS (S3: file, ghi hình, log)
                                        └─ NATS (TLS) ──► orgcs-edge trên robot ──► PX4 / ROS 2 / simulator
 Giám sát: Prometheus · Grafana · Loki (log) · Tempo (trace)
```

- **6 service Go** dùng chung một binary `orgcs`. Chạy được theo hai cách: tách mỗi service một container, hoặc gộp tất cả trong một process khi dev.
- **Edge agent** `orgcs-edge` chạy trên máy tính của robot. Nó chủ động kết nối ra NATS và kiểm tra lại mọi lệnh (Guard + watchdog).
- Có ba luồng dữ liệu tách nhau:
  - telemetry: NATS Core, rồi stream tới browser;
  - video: LiveKit, không đi qua backend;
  - điều khiển: lease + TTL + sequence.

Chi tiết: [`docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md).

---

## 2. Chạy nhanh

Yêu cầu: Docker + Docker Compose v2.24 trở lên, `make`, `openssl`, `python3`. Để sửa code backend: Go ≥ 1.26 (đặt sẵn trong `~/.local/go`). Chỉ cần `buf` khi sửa file `.proto`.

```bash
make up        # lần đầu: tự tạo .env (mật khẩu dev) và chứng chỉ TLS, build, chạy toàn bộ
make smoke     # kiểm tra qua gateway bằng token Keycloak thật (fleet, telemetry, lease+STOP, camera, mission)
make tiles     # (một lần) tải bản đồ tự host cho vùng lab
```

`make up` chạy: hạ tầng, 6 service, gateway, 5 robot giả lập kèm camera giả lập, và bộ giám sát. Máy yếu thì bỏ giám sát: `make up PROFILES="app sim"`.

| Địa chỉ | Dịch vụ | Đăng nhập |
|---|---|---|
| `http://localhost:8080` | **API gateway**: frontend gọi vào đây | token Keycloak |
| `http://localhost:8180` | Keycloak (realm `orgcs`, client `orgcs-web`) | xem dưới |
| `http://localhost:3001` | **Grafana**: dashboard "ORGCS — Tổng quan", log, trace | `admin` / `GRAFANA_ADMIN_PASSWORD` |
| `http://localhost:9090` | Prometheus (metric, alert rules) | |
| `ws://localhost:7880` | LiveKit (video) | token từ MediaService |
| `localhost:4222` | NATS: robot kết nối vào đây (TLS) | nkey hoặc mật khẩu theo robot |
| `localhost:8333` | SeaweedFS S3 API | `ORGCS_S3_ACCESS_KEY` |
| `http://localhost:8222` | NATS monitoring | |

Grafana, Prometheus và S3 chỉ nghe trên `127.0.0.1`.

Tài khoản dev (mật khẩu `dev-password`): `viewer`, `researcher`, `operator`, `operator2`, `maintainer`, `admin` thuộc nhóm `lab-a`, và `outsider` thuộc nhóm `lab-b`. `outsider` dùng để kiểm tra rằng người ngoài nhóm không thấy robot của nhóm khác.

Gọi thử API:

```bash
T=$(curl -s localhost:8180/realms/orgcs/protocol/openid-connect/token -d grant_type=password \
  -d client_id=orgcs-web -d username=viewer -d password=dev-password | python3 -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
curl -s -X POST localhost:8080/orgcs.api.v1.FleetService/ListRobots \
  -H "Authorization: Bearer $T" -H 'Content-Type: application/json' -d '{}'
```

### Chạy backend trên máy, không Docker cho service (tiện khi sửa code)

```bash
make infra                 # NATS, PostGIS, Keycloak, LiveKit, SeaweedFS trong Docker
make run-backend-devauth   # 6 service trong 1 process, nhận token "Bearer dev:<user>" (không cần Keycloak)
make run-sim               # 5 robot giả lập (terminal khác)
curl -X POST localhost:8080/orgcs.api.v1.FleetService/ListRobots \
  -H 'Authorization: Bearer dev:operator' -H 'Content-Type: application/json' -d '{}'
```

`make run-backend` giống lệnh trên nhưng dùng Keycloak thật. Chế độ `dev:<user>` bị **chặn cứng** khi `ORGCS_ENV=production`.

---

## 3. Tất cả lệnh

`make help` liệt kê đầy đủ. Các lệnh hay dùng:

| Nhóm | Lệnh | Việc |
|---|---|---|
| Stack Docker | `make up` / `make down` / `make ps` / `make logs` | Chạy, dừng (giữ dữ liệu), xem trạng thái, xem log |
| | `make obs` | Chỉ bật bộ giám sát |
| | `make smoke` | Kiểm thử toàn tuyến qua gateway |
| Test | `make test` / `make test-race` | Unit test (có race detector) |
| | `make test-integration` | End-to-end với NATS, PostGIS, SeaweedFS thật |
| | `make lint` / `make fmt` / `make cover` | vet + gofmt, format, độ phủ |
| Build | `make build` | `backend/bin/orgcs` và `backend/bin/orgcs-edge` |
| | `make images` | Image Docker `orgcs/server`, `orgcs/edge` |
| Hợp đồng | `make proto` / `make proto-ts` | Sinh lại code Go / TypeScript từ `proto/` |
| Bảo mật | `make certs` / `make certs-renew` | Tạo CA riêng + chứng chỉ NATS / cấp lại chứng chỉ |
| | `make nats-users` | Sinh lại `deploy/nats/auth.conf` |
| Production | `make prod-up` / `make prod-down` / `make prod-ps` | Chạy bản production (mục 7) |
| Bản đồ | `make tiles` | Tải gói bản đồ offline |

Script trong `scripts/`:

| Script | Việc |
|---|---|
| `enroll-robot.sh <id> --vehicle ugv ...` | Đăng ký robot thật, cấp nkey, gói cấu hình cho robot |
| `revoke-robot.sh <id> "lý do"` | Cách ly robot, xoá credential, ngắt kết nối ngay |
| `gen-secrets.sh [--production ...]` | Sinh `.env` với mật khẩu/key ngẫu nhiên |
| `gen-certs.sh` | CA riêng + chứng chỉ TLS cho NATS (gọi qua `make certs`) |
| `field-probe.sh` | Chạy **trên robot**, ngoài trời không có GCS: ghi log PX4 + mốc thử nghiệm, đóng gói gửi về |
| `smoke.sh` | Kiểm thử qua gateway (gọi qua `make smoke`) |

---

## 4. Cấu hình, API key và mật khẩu

Mọi cấu hình đọc từ biến môi trường `ORGCS_*`. Mẫu có chú thích đầy đủ nằm ở [`.env.example`](../.env.example). `make up` chép mẫu này thành `.env` với **mật khẩu dev**.

**Trước khi dùng chung (lab, thực địa) hãy sinh secret mới:**

```bash
make down
scripts/gen-secrets.sh --force     # mọi mật khẩu/secret/key: ngẫu nhiên 32–40 ký tự
docker volume rm orgcs_pg-data orgcs_grafana-data   # hai volume này lưu mật khẩu cũ từ lần khởi tạo đầu (MẤT DỮ LIỆU: backup trước)
make up
```

| Biến | Dùng cho | Ai đọc |
|---|---|---|
| `POSTGRES_PASSWORD`, `ORGCS_DB_<SERVICE>_PASSWORD` | Superuser và role riêng của từng service (fleet, telemetry, mission, control, audit) | Postgres, service |
| `ORGCS_DB_MONITOR_PASSWORD` | Role chỉ đọc thống kê cho `postgres-exporter` | Postgres, exporter |
| `ORGCS_NATS_<SERVICE>_PASSWORD` | User NATS riêng, quyền tối thiểu cho từng service trong Docker | NATS, service |
| `ORGCS_NATS_SERVICE_PASSWORD` | User NATS gộp (`orgcs-svc`) khi chạy `orgcs all` trên máy dev và khi chạy integration test | NATS |
| `ORGCS_LIVEKIT_API_KEY` / `_SECRET` | Ký token camera (viewer/publisher) | LiveKit, media |
| `ORGCS_S3_ACCESS_KEY` / `_SECRET_KEY` | Object storage SeaweedFS | SeaweedFS, service |
| `KC_BOOTSTRAP_ADMIN_*` | Tài khoản quản trị Keycloak (master realm) | Keycloak |
| `GRAFANA_ADMIN_PASSWORD` | Đăng nhập Grafana | Grafana |
| `ORGCS_RATE_LIMIT_RPS` / `_BURST` / `_MAX_INFLIGHT` | Giới hạn request theo **IP client** (mặc định 50 req/s, burst 100, 64 request đồng thời) | mọi service |
| `ORGCS_TLS_SANS` | Tên và IP mà robot dùng để gọi NATS, ghi vào chứng chỉ (ví dụ `IP:192.168.0.15`) | `make certs` |
| `ORGCS_NATS_ALLOW_PLAINTEXT` | `true` khi dev hoặc đang chuyển đổi, `false` ở production (bắt buộc TLS) | NATS |

Credential của robot **không nằm trong `.env`**. Mỗi robot có một nkey riêng do `enroll-robot.sh` cấp (mục 5). `.env`, `deploy/certs/`, `deploy/robots/` và `deploy/nats/robots.local` đều đã được gitignore: không bao giờ commit chúng.

---

## 5. Robot

### Robot giả lập

`make up` (hoặc `make run-sim`) chạy 5 robot: `ugv-001`, `ugv-002`, `usv-001`, `uav-001`, `ugv-101`. Chúng có camera giả lập và chèn lỗi theo cấu hình: mất GPS, trễ, rớt gói. Định nghĩa trong `deploy/seed/sim-fleet.json`.

### Robot thật

```bash
scripts/enroll-robot.sh ugv-201 --vehicle ugv --name "UGV 201 (PX4)" --model px4-rover \
  --nats-url tls://192.168.0.15:4222,tls://100.106.142.100:4222 \
  --mavlink 'serial:///dev/serial/by-id/usb-FTDI_FT231X_USB_UART_D30EZFQW-if00-port0:57600'
```

Script này:
1. Đăng ký robot (có audit).
2. Sinh **nkey**: server chỉ giữ public key, seed chỉ nằm trên robot.
3. Reload NATS mà không ngắt robot khác.
4. Ghi gói cấu hình `deploy/robots/{ugv-201.env, ugv-201.nk, nats-ca.pem}`, rồi in sẵn lệnh cài lên robot.

Trên robot, agent chạy thành systemd service ([`deploy/edge/orgcs-edge.service`](../deploy/edge/orgcs-edge.service)). Hướng dẫn đầy đủ:
- [`docs/runbooks/ENROLL_ROBOT.md`](../docs/runbooks/ENROLL_ROBOT.md)
- [`docs/runbooks/FIRST_PX4_UGV.md`](../docs/runbooks/FIRST_PX4_UGV.md)

```bash
orgcs-edge run                       # đọc cấu hình từ /etc/orgcs/edge.env
orgcs-edge probe --mavlink-endpoint serial:///dev/ttyACM0   # ghi log PX4 không cần GCS
orgcs-edge keygen /path/robot.nk     # sinh nkey (enroll-robot.sh gọi lệnh này)
```

Xe **UGV 201** (Intel NUC + Pixhawk 6X + PX4 rover, radio SiK trên TELEM1):
- Từ 2026-11-20 xe kết nối bằng nkey qua TLS 1.3.
- Adapter chỉ đọc. Các thử nghiệm trong nhà T1–T6 đã đạt. T7–T10 cần làm ngoài trời có GPS.

---

## 6. Giám sát, log, trace

Mở Grafana `http://localhost:3001`. Dashboard **ORGCS — Tổng quan** có:
- thành phần nào đang chạy;
- số robot online;
- lease đang mở;
- RPC/s, độ trễ p95, lỗi theo mã;
- request bị rate limit;
- frame từ robot bị từ chối;
- lệnh điều khiển;
- NATS, Postgres, CPU/RAM;
- log warn/error.

- **Log** (Loki): mọi container gửi về tự động. Trong Grafana, mục Explore, chọn Loki, ví dụ `{service="control", level="ERROR"}`.
- **Trace** (Tempo):
  - Mỗi lời gọi API là một trace.
  - Từ log có `trace_id` bấm sang được trace, và ngược lại.
  - Tỉ lệ lấy mẫu chỉnh bằng `OTEL_TRACES_SAMPLER_ARG`.
- **Alert** (Prometheus): 10 luật, gồm thành phần chết, tỉ lệ lỗi API, API chậm, rate limit, robot gửi frame sai, lệnh điều khiển thất bại, NATS slow consumer, Postgres. Chưa có kênh báo (Telegram/email). Xem [`docs/runbooks/OBSERVABILITY.md`](../docs/runbooks/OBSERVABILITY.md).

---

## 7. Bảo mật và production

Đã có:
- **Rate limit theo IP** ở mọi service. Chỉ gateway được khai IP thật qua `X-Forwarded-For`, nên client không giả IP được.
- Body request tối đa 4 MiB (service) và 8 MB (gateway).
- **NATS TLS** dùng CA riêng.
- **Mỗi service một user NATS** với quyền tối thiểu. Ví dụ service media không gửi được lệnh điều khiển robot; điều này đã được kiểm chứng.
- **Robot dùng nkey**.
- Mỗi service một role Postgres.
- Token camera ngắn hạn.
- Process production **từ chối khởi động** nếu còn mật khẩu dev, NATS chưa TLS, hoặc CORS là `localhost`/`*`.

Chạy production có domain và HTTPS tự động:

```bash
scripts/gen-secrets.sh --production --domain gcs.example.org --auth-domain auth.example.org
make prod-up
```

Bản production:
- Có HTTPS tự động (Let's Encrypt).
- Keycloak chạy production mode, không có user dev, bắt đổi mật khẩu và bật 2FA cho admin.
- NATS bắt buộc TLS.
- Chỉ mở cổng 80/443, 4222 và cổng media của LiveKit.

Đã chạy thử trên máy này với `*.localhost`. Xem [`docs/runbooks/PRODUCTION.md`](../docs/runbooks/PRODUCTION.md) và [`docs/SECURITY.md`](../docs/SECURITY.md).

---

## 8. Cấu trúc thư mục backend

```text
backend/
├── cmd/
│   ├── orgcs/            # server: `orgcs all | fleet | telemetry | mission | control | media | audit`
│   ├── orgcs-edge/       # edge agent: `run | sim | probe | keygen | version`
│   └── fake-px4/         # PX4 giả để diễn tập adapter MAVLink không cần phần cứng
├── gen/                  # code sinh từ proto/ (commit sẵn, không sửa tay)
├── internal/
│   ├── app/              # wiring: NATS, HTTP server, interceptor, object store
│   ├── services/         # fleet · telemetry · mission · control · media · audit
│   ├── platform/         # config, auth/RBAC, server, ratelimit, tracing, metrics,
│   │                     # natsx, objstore, database, auditlog, pubsub, logging
│   ├── edge/             # agent (Guard, watchdog) + adapters: simulator, mavlink (PX4), ros2
│   ├── urp/              # Universal Robot Protocol: subject, validate, checksum, frame
│   ├── geo/              # hình học, geofence
│   └── fleetview/        # read-model registry (NATS KV) dùng chung
├── test/integration/     # end-to-end: mọi service + NATS + PostGIS + SeaweedFS + robot giả lập
└── Dockerfile            # target `server` và `edge`
```

Thêm service hoặc RPC mới: [`docs/runbooks/LOCAL_DEV.md`](../docs/runbooks/LOCAL_DEV.md). Tham chiếu API cho frontend: [`docs/API.md`](../docs/API.md).

---

## 9. Sự cố thường gặp

| Triệu chứng | Cách xử lý |
|---|---|
| `make up` báo container `unhealthy` | Chạy `docker logs orgcs-<service>-1`. Thường là `.env` thiếu biến mới: so lại với `.env.example` |
| API trả `resource_exhausted` (HTTP 429) | Bị rate limit theo IP. Tăng `ORGCS_RATE_LIMIT_*` nếu là sử dụng thật |
| Robot không lên (`NEVER_SEEN`) | Xem `docker logs orgcs-nats-1`: `Authorization Violation` nghĩa là sai credential (enroll lại); lỗi TLS nghĩa là thiếu `ORGCS_NATS_CA_FILE` hoặc IP không có trong `ORGCS_TLS_SANS` (`make certs-renew`) |
| Grafana trống | `make obs`, rồi kiểm tra target ở `http://localhost:9090/targets` |
| `unauthenticated: ... issuer` | `ORGCS_OIDC_ISSUER` phải khớp đúng URL mà browser dùng để đăng nhập Keycloak |

Thêm: [`docs/runbooks/OPERATIONS.md`](../docs/runbooks/OPERATIONS.md).
