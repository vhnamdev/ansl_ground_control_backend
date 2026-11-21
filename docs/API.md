# API reference (browser-facing, `orgcs.api.v1`)

Nguồn sự thật: [`proto/orgcs/api/v1/*.proto`](../proto/orgcs/api/v1). Tài liệu này tóm tắt quyền và hành vi cho từng RPC.

**Giao thức**: ConnectRPC trên HTTP/1.1 hoặc HTTP/2, endpoint `POST {base}/orgcs.api.v1.<Service>/<Method>`. Nhận cả JSON (`application/json`) và protobuf nhị phân (`application/proto`). Server-streaming dùng `application/connect+json|proto`. gRPC và gRPC-Web cũng được hỗ trợ.

**Auth**: mọi RPC đều yêu cầu `Authorization: Bearer <access_token>` (Keycloak). Khi `ORGCS_AUTH_MODE=dev`, server nhận thêm `Bearer dev:<user>`. Không có RPC ẩn danh. `/healthz`, `/readyz`, `/metrics` là HTTP thường.

**Phạm vi robot**: user chỉ thấy robot có `access_groups` giao với `groups` của mình. `admin` thấy mọi robot. Robot không có group nào thì chỉ admin thấy (fail closed). Robot ngoài phạm vi trả về `not_found`, giống hệt robot không tồn tại.

```bash
# Ví dụ bằng curl (JSON)
curl -X POST localhost:8080/orgcs.api.v1.TelemetryService/GetLatestStates \
  -H 'Authorization: Bearer dev:viewer' -H 'Content-Type: application/json' \
  -d '{"robotIds":["ugv-001"]}'
```

## Quyền theo role

Có ba role: admin, member, viewer. Quyền theo role chỉ là điều kiện cần; điều kiện đủ là quyền trên **từng robot** (owner, hoặc được chia sẻ xem/lái).

| Permission | admin | member | viewer |
|---|:-:|:-:|:-:|
| `robot.view`, `mission.view`, `media.view`, `alert.view` | ✓ (mọi robot) | ✓ (robot của mình hoặc được chia sẻ) | ✓ (robot được chia sẻ) |
| `robot.create` (tạo/sửa robot của mình, đặt khoá), `robot.share` | | ✓ | |
| `mission.edit`, `mission.publish`, `mission.upload` | | ✓ (cần quyền lái) | |
| `control.lease`, `control.command` | | ✓ (cần quyền lái) | |
| `control.stop` | ✓ | ✓ (cần quyền lái) | |
| `control.revoke`, `fleet.maintain` (quarantine, chuyển robot), `audit.view` | ✓ | | |
| `user.manage` (tạo/xoá tài khoản, reset mật khẩu) | ✓ | | |
| `alert.ack` | ✓ | ✓ | |

Admin **không** lái và không chạy mission. Member quên mật khẩu thì tự dùng "Forgot password?" ở trang đăng nhập (link gửi qua email).

Tài khoản dev (mật khẩu `dev-password`): `admin`, `member1`, `member2`, `viewer1`.

## IdentityService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `GetMe` | đăng nhập | Trả về `roles`, `groups`, `permissions` |

## FleetService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `ListRobots` | `robot.view` | Lọc theo `vehicleType`, `site`, `tag` |
| `GetRobot` | `robot.view` | |
| `RegisterRobot` | `robot.create` (member) | Người đăng ký **là chủ sở hữu**. `robotId` khớp `^[a-z0-9][a-z0-9-]{1,62}$` ([runbook](runbooks/ENROLL_ROBOT.md)) |
| `UpdateRobot` | chủ sở hữu | Sửa tên, site, tags (`accessGroups` không còn dùng) |
| `ShareRobot` / `UnshareRobot` | chủ sở hữu (`robot.share`) | VIEW cho member/viewer, DRIVE chỉ cho member. Mất quyền DRIVE thì lease bị thu hồi |
| `TransferRobot` | `fleet.maintain` (admin) | Chủ mới phải là member |
| `SetRobotKey` | chủ sở hữu | Public nkey (`U…`). NATS cho robot vào qua **auth callout**: chỉ khi robot có chủ và đang bật. Thay key → kết nối cũ bị cắt |
| `RevokeRobotKey` | chủ sở hữu hoặc admin | Bắt buộc `reason`. Robot bị ngắt kết nối ngay |
| `SetRobotEnabled` | `fleet.maintain` | Khi disable (quarantine) bắt buộc có `reason`. Robot quarantined bị từ chối lease, lệnh (trừ STOP), upload |
| `WatchFleet` ⇶ | `robot.view` | Snapshot rồi `upsert` / `removedRobotId` |

`Robot.connectivity` được suy ra từ heartbeat (`robot.<id>.health`, khoảng 1 Hz) theo **đồng hồ server**: STALE sau 3 s, OFFLINE sau 10 s (cấu hình được).

## TelemetryService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `GetLatestStates` | `robot.view` | `robotIds` rỗng nghĩa là mọi robot nhìn thấy được |
| `WatchTelemetry` ⇶ | `robot.view` | `maxRateHz` trong (0, 50], mặc định 10. Coalescing theo kiểu latest-wins. `FreshnessChange` không bao giờ bị gộp |
| `GetStateHistory` | `robot.view` | Lấy mẫu 1 Hz. Khoảng thời gian ≤ 7 ngày. `maxPoints` ≤ 10000, mặc định 2000 |

Freshness tính theo thời điểm server nhận: FRESH < 2 s ≤ STALE < 10 s ≤ OFFLINE.

## MissionService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `CreateMission` | `mission.edit` | Tự validate ngay khi tạo |
| `GetMission`, `ListMissions` | `mission.view` | Phân trang bằng `pageToken` |
| `UpdateMission` | `mission.edit` | `expectedRevision` sai sẽ trả `aborted` |
| `DeleteMission` | `mission.edit` | Soft delete. Các version đã publish vẫn được giữ |
| `ValidateMission` | `mission.view` | Truyền `missionId`, hoặc `plan` để validate trực tiếp |
| `PublishMission` | `mission.publish` | Validate lại tại thời điểm publish. Có lỗi ERROR sẽ trả `failed_precondition` |
| `ListMissionVersions`, `GetMissionVersion` | `mission.view` | Version là bất biến |
| `UploadMission` | `mission.upload` + DRIVE trên robot | Robot phải ONLINE và enabled. Chờ ACK tối đa 5 s, so khớp checksum. `requestId` (≤ 64 ký tự `[A-Za-z0-9-]`): gửi lại cùng id trả về đúng upload cũ, không gửi lại; cùng id cho yêu cầu khác → `invalid_argument` |
| `ListUploads` | `mission.view` | Trạng thái chạy thật trên robot |
| `ImportQgcPlan` | `mission.edit` | QGC `.plan` v1. Item không hỗ trợ được bỏ qua và báo trong `warnings` |
| `ExportQgcPlan` | `mission.view` | Xuất bản nháp hiện tại hoặc một `version` |

Mã lỗi validation (`ValidationIssue.code`): `mission.name_required`, `mission.empty`, `mission.too_many_items`, `mission.vehicle_type_required`, `item.kind_unsupported`, `item.position_missing`, `item.position_invalid`, `item.speed_out_of_range`, `item.acceptance_out_of_range`, `item.hold_out_of_range`, `item.outside_geofence`, `item.inside_exclusion`, `item.duplicate` (warning), `item.long_leg` (warning), `leg.crosses_exclusion`, `leg.leaves_geofence`, `geofence.*`, `uav.takeoff_first`, `uav.no_landing` (warning), `uav.altitude_reference`, `uav.altitude_non_positive`, `uav.altitude_above_fence`, `robot.vehicle_type_mismatch`, `robot.missions_unsupported`, `robot.capabilities_unknown` (warning), `defaults.*`.

## ControlService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `AcquireLease` | `control.lease` | Robot phải ONLINE, enabled và có control capability. Lease đang bị người khác giữ sẽ trả `failed_precondition`. Gọi lại khi đã giữ lease sẽ gia hạn |
| `RenewLease` | `control.lease` | Gọi theo `renewIntervalMs` (khoảng ttl/3) |
| `ReleaseLease` | `control.lease` | Idempotent |
| `RevokeLease` | `control.revoke` | Bắt buộc có `reason`. Được audit |
| `GetLease` | `robot.view` | |
| `SendSetpoint` | `control.command` | Fire-and-forget, TTL 300 ms, **không retry**. Vượt giới hạn trả `invalid_argument` |
| `IssueCommand` | `control.command` + DRIVE (admin chỉ STOP) | Chờ ACK tối đa 3 s, hết hạn là `EXPIRED`. Lệnh nguy hiểm cần `confirmed`. `requestId` chống gửi trùng như `UploadMission`. `setOperatingMode`: MISSION / IDLE (AI → edge `NOT_SUPPORTED`; MANUAL → `invalid_argument`, chỉ chọn bằng RC). `missionStart` chỉ chạy khi robot báo MISSION |
| `ListCommands` | `robot.view` | Lịch sử lệnh rời rạc |
| `WatchControl` ⇶ | `robot.view` | Lease, CommandRecord, setpoint bị edge từ chối |

`CommandStatus`: `DENIED` (server từ chối), `SENT`, `ACCEPTED` (edge nhận), `APPLIED` (edge xác nhận hiệu lực), `REJECTED` (edge từ chối, xem `rejectReason`), `FAILED`, `EXPIRED` (không có ACK).

`RobotState.mode.operatingMode`: IDLE / MANUAL (công tắc RC, thắng mọi lệnh từ xa) / MISSION / AI. `mode.rc`: kênh RC (µs), `stale` khi > 1 s không có RC_CHANNELS.

## UserService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `ListUsers` | `user.manage` (admin) | Chỉ tài khoản có role của GCS |
| `CreateUser` | `user.manage` | member hoặc viewer, mật khẩu ≥ 12 ký tự do admin đặt (không buộc đổi), email bắt buộc |
| `DeleteUser` | `user.manage` | Không xoá được admin hay chính mình. Robot của member bị quarantine, mất chủ, mất key |
| `ResetPassword` | `user.manage` | Admin đặt mật khẩu mới trực tiếp |
| `RequestPasswordReset` | **không cần đăng nhập** | "Quên mật khẩu": ghi một yêu cầu chờ admin. Luôn trả OK như nhau (không lộ tài khoản nào tồn tại) |
| `ListPasswordResetRequests` | `user.manage` | Yêu cầu đang chờ (và 7 ngày gần nhất nếu `includeDecided`) |
| `DecidePasswordReset` | `user.manage` | Duyệt: Keycloak gửi email link đặt mật khẩu mới (hiệu lực 1 giờ). Từ chối: không có gì thay đổi. Quyết định lần hai → `failed_precondition` |

## MediaService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `ListCameras` | `media.view` | Lấy từ capability của robot, availability lấy từ health |
| `OpenCameraSession` | `media.view` | JWT LiveKit chỉ subscribe được 1 room/camera, TTL 10 phút, identity riêng cho mỗi phiên |

## AuditService / AlertService

| RPC | Quyền | Ghi chú |
|---|---|---|
| `ListAuditEntries` | `audit.view` | Lọc theo robot, actor, `actionPrefix` (ví dụ `control.`), khoảng thời gian. Non-admin chỉ thấy robot trong nhóm |
| `ListRobotEvents` | `robot.view` | Event do robot phát (mission, safety, command...) |
| `ListAlerts` | `alert.view` | `activeOnly` |
| `AcknowledgeAlert` | `alert.ack` | Alert sinh từ event (`event.*`) sẽ đóng khi ack |
| `WatchAlerts` ⇶ | `alert.view` | |

Alert rule tích hợp sẵn: `battery.low` (< 25 %, clear > 30 %), `battery.critical` (< 10 %, clear > 15 %), `gps.invalid` (> 3 s), `control.watchdog_tripped`, `safety.estop`, `link.stale`, `link.offline`, `event.<code>` (robot event mức ERROR trở lên).

⇶ = server-streaming.

## Mã lỗi

Xem [`frontend/README.md` §7](../frontend/README.md#7-mã-lỗi).
