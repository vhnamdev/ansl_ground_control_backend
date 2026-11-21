# Kiến trúc

Tài liệu mô tả **những gì đã triển khai**. Định hướng đầy đủ nằm ở [MASTER_PLAN_V1](MASTER_PLAN_V1.md). Các quyết định có lý do nằm ở [adr/](adr).

## 1. Thành phần

| Thành phần | Binary / image | Trách nhiệm | Lưu trữ |
|---|---|---|---|
| **fleet** | `orgcs fleet` | Registry robot, capability, connectivity (từ heartbeat), IdentityService | schema `fleet` + KV `fleet_registry` (là writer duy nhất) |
| **telemetry** | `orgcs telemetry` | Ingest + validate state/health, latest-value, freshness, stream throttle, lịch sử 1 Hz | schema `telemetry` (partition theo ngày) |
| **mission** | `orgcs mission` | Draft, validate, version bất biến, upload có checksum ACK, theo dõi trạng thái chạy | schema `mission` (+ PostGIS route) |
| **control** | `orgcs control` | Lease độc quyền, vòng đời lệnh, sequence, gửi setpoint | schema `control` |
| **media** | `orgcs media` | Danh mục camera, token LiveKit theo từng camera (viewer + publisher) | — |
| **audit** | `orgcs audit` | Lưu audit + robot event từ JetStream, alert engine | schema `audit` |
| **gateway** | Caddy | Một origin cho browser, định tuyến theo Connect service, TLS | — |
| **tiles** | Martin | Vector tiles PMTiles cho vùng lab tại `/tiles/*`. Gateway phục vụ style, font, sprite tại `/map/*` (ADR-010) | — |
| **edge agent** | `orgcs-edge` | Chạy trên robot: telemetry, Guard (lease/TTL/seq/mode/bounds), watchdog, outbox event, camera publisher | — |
| **simulator** | adapter trong `orgcs-edge` | UGV/USV/UAV kinematic, mission, fault injection | — |

Cùng một code chạy được theo hai cách:

- `orgcs all`: một process, dùng khi dev.
- Một container cho mỗi service: dùng trong compose. Gateway Caddy route theo prefix `/orgcs.api.v1.<Service>/`.

## 2. Ownership dữ liệu (ADR-002)

- Mỗi service sở hữu **một schema** và (khi triển khai) **một role Postgres**. Role chỉ có quyền trên schema của mình (`deploy/postgres/init/00-init.sh`). Không service nào đọc hay ghi bảng của service khác.
- Dữ liệu cần dùng chéo được chia sẻ qua **read-model trên NATS**:
  - `fleet_registry` (JetStream KV): fleet ghi, các service khác watch (`internal/fleetview`). Nhờ vậy kiểm tra quyền robot trên hot path không cần gọi RPC đồng bộ.
  - Audit: mọi service publish `audit.<service>.<action>` vào stream `AUDIT`. Chỉ audit worker ghi DB.
  - Robot event: stream `ROBOT_EVENTS` (`robot.*.event`). Mission (durable consumer `mission-service`) và audit (durable consumer `audit-worker-events`) đọc độc lập, xử lý idempotent theo `event_id`.

## 3. Luồng dữ liệu

### Telemetry (Core NATS, at-most-once)

```text
adapter.State() --10 Hz--> agent (Header: seq, session, monotonic) --> robot.<id>.telemetry.state
  --> telemetry: robot đã đăng ký? -> ValidateState (NaN/Inf, phạm vi, header khớp subject) -> sequence tăng dần?
      -> latest[robot] (receive time = đồng hồ server) -> subscriber (latest-wins, rate-limit theo robot)
      -> history (1 Hz, COPY theo lô mỗi 1 s)
```

- Robot không bao giờ được tin về thời gian. Freshness và connectivity dùng đồng hồ server.
- Agent tắt reconnect buffer của NATS. Telemetry sinh ra lúc mất mạng sẽ bị bỏ, không phát lại như dữ liệu live. Event được giữ trong outbox và gửi lại (JetStream dedup theo `Nats-Msg-Id`).

### Control (Core NATS, không bao giờ qua JetStream)

```text
Browser --SendSetpoint--> control: RBAC -> robot visible/enabled -> capability frame/limits
        -> UPDATE active_leases SET sequence=sequence+1 WHERE lease, robot, operator, chưa hết hạn   (1 câu SQL atomic)
        -> publish robot.<id>.control.setpoint {lease, seq, issued_at, expires_at, ttl}
   edge Guard: lease khớp & còn hạn (đồng hồ monotonic) -> |now-issued| ≤ 2s -> chưa expires_at
        -> seq > last -> mode cho phép -> trong giới hạn -> adapter.ApplySetpoint
   edge watchdog (50 Hz): không có setpoint còn hiệu lực -> adapter.Hold() + event watchdog.tripped
```

Lệnh rời rạc (`IssueCommand`) dùng NATS request-reply với `CommandAck`. Lease được phát lại mỗi 2 s để edge vừa reconnect bắt kịp. Chi tiết: [SAFETY_BOUNDARY](SAFETY_BOUNDARY.md).

### Mission

```text
draft(revision n) --Publish--> versions(v, checksum=sha256(canonical items+fence+defaults), route PostGIS)
  --Upload--> robot.<id>.mission.upload (request) --> robot tự tính lại checksum --> ACK
  --> uploads: PENDING -> ACKNOWLEDGED | REJECTED | TIMEOUT
  --MissionStart(id, version, checksum) qua control--> robot so khớp lại --> event mission.* --> uploads: ACTIVE -> COMPLETED...
```

### Media

```text
edge: request robot.<id>.media.publisher_token --> media kiểm tra registry/camera --> JWT publish-only (room cam-<robot>-<camera>)
edge chạy publisher bên ngoài (GStreamer / lk) với $LIVEKIT_TOKEN --> LiveKit SFU
browser: OpenCameraSession --> JWT subscribe-only cho đúng room đó --> livekit-client
```

Video không bao giờ đi qua backend hoặc edge agent.

## 4. NATS subjects và quyền

| Subject | Hướng | Ghi chú |
|---|---|---|
| `robot.<id>.announce` | robot → | Identity + capability (lúc kết nối và mỗi 15 s) |
| `robot.<id>.telemetry.state` | robot → | RobotState khoảng 10 Hz |
| `robot.<id>.health` | robot → | Kiêm heartbeat, khoảng 1 Hz |
| `robot.<id>.event` | robot → | Được JetStream `ROBOT_EVENTS` lưu lại |
| `robot.<id>.control.ack` | robot → | Thông báo setpoint bị từ chối |
| `robot.<id>.media.publisher_token` | robot ⇄ | Request/reply |
| `robot.<id>.control.lease` | → robot | Grant/renew/revoke |
| `robot.<id>.control.setpoint` | → robot | Fire-and-forget |
| `robot.<id>.control.command` | → robot ⇄ | Request/reply CommandAck |
| `robot.<id>.mission.upload` | → robot ⇄ | Request/reply MissionUploadAck |
| `audit.<service>.<action>` | service → | Stream `AUDIT` |

Mỗi robot có một NATS user (`deploy/nats/auth.conf`, sinh bằng `scripts/gen-nats-robots.sh`):

- Chỉ được publish `robot.<id>.>`, trừ các subject điều khiển của chính nó.
- Chỉ được subscribe subject điều khiển và mission của chính nó, cùng `_INBOX.<id>.>`.

`robot_id` bị giới hạn bằng regex để không thể chứa `.`, `*`, `>`.

## 5. Khả năng quan sát

- `/metrics` (Prometheus) trên mọi service: `orgcs_rpc_duration_seconds`, `orgcs_rpc_streams_active`, `orgcs_nats_messages_total{kind,result}` (accepted/rejected/dropped/unregistered), `orgcs_control_commands_total{kind,status}`, `orgcs_control_leases_active`, `orgcs_fleet_robots{connectivity}`.
- `/healthz` (liveness) và `/readyz` (DB + NATS).
- Log slog JSON (`ORGCS_LOG_JSON=true`), không ghi token.
- Chưa có: OpenTelemetry tracing, dashboard Grafana/Loki (Stage 14, xem [stages/STATUS.md](stages/STATUS.md)).

## 6. Thêm một loại robot mới

1. Viết adapter implement `internal/edge/adapter.Adapter`, khai báo `CapabilitySet` chi tiết (frame, giới hạn, mode).
2. `RegisterRobot` và cấp NATS user ([runbook](runbooks/ENROLL_ROBOT.md)).
3. **Không phải sửa** fleet, telemetry, mission, control, media hay frontend nếu loại xe dùng các field URP đã có. UI hiển thị theo capability (plan §1.3, exit gate Stage 10).
