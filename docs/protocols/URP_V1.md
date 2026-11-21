# Universal Robot Protocol (URP) v1

URP là **hợp đồng nội bộ giữa edge agent và server**. Nó không thay thế MAVLink hay ROS 2: adapter dịch qua lại (plan §8.1). Định nghĩa đầy đủ nằm ở [`proto/orgcs/urp/v1`](../../proto/orgcs/urp/v1). Mã hoá trên dây là protobuf nhị phân qua NATS.

## Message families

| File | Message | Subject |
|---|---|---|
| `common.proto` | `Header`, `GeoPosition`, `Vector3`, `Quaternion`, enum `VehicleType`, `Frame`, `AltitudeReference`, `DataQuality`, `Availability` | — |
| `identity.proto` | `Announce{RobotIdentity, CapabilitySet}` | `robot.<id>.announce` |
| `state.proto` | `RobotState` (+ `UgvState`/`UsvState`/`UavState`) | `robot.<id>.telemetry.state` |
| `health.proto` | `HealthReport` (heartbeat) | `robot.<id>.health` |
| `event.proto` | `RobotEvent` | `robot.<id>.event` (JetStream) |
| `command.proto` | `ControlLease`, `CommandEnvelope`, `CommandAck` | `control.lease`, `control.setpoint`, `control.command`, `control.ack` |
| `mission.proto` | `Mission`, `MissionUploadRequest`/`Ack` | `robot.<id>.mission.upload` |
| `media.proto` | `PublisherTokenRequest`/`Response` | `robot.<id>.media.publisher_token` |

## Quy ước

- **Vị trí:** WGS84 độ. `altitude_reference` bắt buộc với UAV (`REL_HOME`, `MSL`, `AGL`).
- **Hướng:** `heading_deg` tính chiều kim đồng hồ từ Bắc thật, trong [0, 360). `attitude` là quaternion của BODY_FLU so với ENU.
- **Vận tốc:** body FLU (x tiến, y trái, z lên), đơn vị m/s và rad/s. Setpoint phải dùng đúng `ControlCapability.frame`.
- **Thời gian:** `source_time_unix_ns` chỉ mang tính tham khảo. `source_monotonic_ns` dùng để sắp xếp. Server tự gán `receive_time_unix_ns` và dùng giá trị này cho freshness.
- **Sequence:** tăng nghiêm ngặt theo (robot, session, loại message). `session_id` đổi khi agent khởi động lại. Frame có sequence không tăng bị bỏ.
- **Giá trị không hợp lệ:** NaN/Inf luôn bị từ chối. Phân biệt `UNKNOWN`, `NOT_SUPPORTED`, `SENSOR_FAULT`, `TEMPORARILY_UNAVAILABLE` (enum `Availability`).
- **Chất lượng dữ liệu:** `DataQuality` có `MEASURED`, `ESTIMATED`, `SIMULATED`, `UNAVAILABLE`.

## Capability (ví dụ UGV giả lập)

```json
{
  "controls": [
    {"kind": "COMMAND_KIND_VELOCITY_SETPOINT", "frame": "FRAME_BODY_FLU", "allowedModes": ["MANUAL"],
     "setpointTimeoutMs": 500, "limits": {"maxLinearXMps": 2, "maxAngularZRadps": 1.5}},
    {"kind": "COMMAND_KIND_HOLD"}, {"kind": "COMMAND_KIND_STOP_MOTION"}, {"kind": "COMMAND_KIND_SET_MODE"},
    {"kind": "COMMAND_KIND_ARM"}, {"kind": "COMMAND_KIND_MISSION_START"}
  ],
  "cameras": [{"cameraId": "front", "width": 1280, "height": 720, "fps": 30, "codec": "h264"}],
  "missions": {"supported": true, "maxItems": 200,
               "itemKinds": ["MISSION_ITEM_KIND_WAYPOINT", "MISSION_ITEM_KIND_LOITER", "MISSION_ITEM_KIND_RETURN_HOME"]},
  "modes": ["MANUAL", "HOLD", "AUTO", "RTL"]
}
```

Capability không có nghĩa là có quyền. Quyền điều khiển đến từ RBAC cộng lease.

## Event code chuẩn

`mission.uploaded`, `mission.started`, `mission.item_reached`, `mission.paused`, `mission.resumed`, `mission.completed`, `mission.aborted`, `mission.failed` (attribute: `upload_id`, `mission_id`, `version`). Ngoài ra: `watchdog.tripped`, `lease.lost`, `lease.expired`, `command.ACK_STATUS_*`, `takeoff.completed`, `landed`, `rtl.arrived`, `battery.depleted`, `estop.engaged`.

## Versioning

- Package là `orgcs.urp.v1`. `buf breaking` (FILE) chạy trong CI để bắt breaking change.
- Phiên bản có dạng `MAJOR.MINOR`. Server hiện nói `1.0` (`urp.SchemaVersion`).
- **Announce bắt buộc khai báo** `RobotIdentity.min_protocol` và `max_protocol`. Nếu adapter để trống, edge agent tự điền phiên bản của chính nó, vì agent là bên mã hoá mọi frame URP.
- Robot tương thích khi dải `[min, max]` của nó chứa major của server. Cùng major thì luôn tương thích, vì trong một major chỉ được thêm field (`buf breaking` kiểm tra điều này).
- Announce không tương thích (sai major, thiếu dải, sai định dạng, `min > max`) sẽ bị bỏ qua: registry không đổi. Fleet ghi audit `fleet.announce` với outcome `DENIED`, lý do có dải phiên bản robot khai báo, tối đa một lần mỗi phút cho mỗi robot. Metric `announce{result="incompatible"}`.
- Mọi frame có `header.schema_version` khác major của server đều bị từ chối như frame lỗi. Header để trống vẫn được chấp nhận, dành cho agent cũ.
- Thêm field là thay đổi tương thích. Đổi nghĩa field hoặc đổi cách mã hoá checksum thì phải tạo v2.
