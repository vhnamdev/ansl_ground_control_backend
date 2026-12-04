# Universal Robot Protocol (URP) v1

URP is the **internal contract between the edge agent and the server**. It does not replace MAVLink or ROS 2: adapters translate in both directions. The full definition lives in [`proto/orgcs/urp/v1`](../../proto/orgcs/urp/v1). On the wire it is binary protobuf over NATS.

## Message families

| File | Message | Subject |
|---|---|---|
| `common.proto` | `Header`, `GeoPosition`, `Vector3`, `Quaternion`, enums `VehicleType`, `Frame`, `AltitudeReference`, `DataQuality`, `Availability` | — |
| `identity.proto` | `Announce{RobotIdentity, CapabilitySet}` | `robot.<id>.announce` |
| `state.proto` | `RobotState` (+ `UgvState`/`UsvState`/`UavState`, tuning `parameters`) | `robot.<id>.telemetry.state` |
| `health.proto` | `HealthReport` (heartbeat) | `robot.<id>.health` |
| `event.proto` | `RobotEvent` | `robot.<id>.event` (JetStream) |
| `command.proto` | `ControlLease`, `CommandEnvelope`, `CommandAck` | `control.lease`, `control.setpoint`, `control.command`, `control.ack` |
| `mission.proto` | `Mission`, `MissionUploadRequest`/`Ack` | `robot.<id>.mission.upload` |
| `media.proto` | `PublisherTokenRequest`/`Response` | `robot.<id>.media.publisher_token` |

## Conventions

- **Position:** WGS84 degrees. `altitude_reference` is required for UAVs (`REL_HOME`, `MSL`, `AGL`).
- **Orientation:** `heading_deg` clockwise from true north, in [0, 360). `attitude` is the BODY_FLU quaternion relative to ENU.
- **Velocity:** body FLU (x forward, y left, z up), m/s and rad/s. Setpoints must use the frame in `ControlCapability.frame`.
- **Time:** `source_time_unix_ns` is informational only. `source_monotonic_ns` is used for ordering. The server stamps `receive_time_unix_ns` and uses it for freshness.
- **Sequence:** strictly increasing per (robot, session, message type). `session_id` changes when the agent restarts. Frames whose sequence does not increase are dropped.
- **Invalid values:** NaN/Inf are always refused. `UNKNOWN`, `NOT_SUPPORTED`, `SENSOR_FAULT` and `TEMPORARILY_UNAVAILABLE` are distinct (`Availability` enum).
- **Not measured vs zero (2026-11-27):** `RobotState.ground_speed_mps/course_deg`, all `UgvState` scalars, `HealthReport.cpu_percent/memory_percent/temperature_c` and all `LinkMetrics` numbers use proto3 `optional`. Absent = not measured (UI shows N/A, history stores NULL); present `0` is a real measurement. Wire-compatible with older peers; an older Edge cannot mark presence, so its zeros arrive as absent (conservatively shown as N/A).
- **Data quality:** `DataQuality` is `MEASURED`, `ESTIMATED`, `SIMULATED` or `UNAVAILABLE`.

## Capabilities (simulated UGV example)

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

A capability is not a permission. The right to drive comes from RBAC plus a lease.

## Standard event codes

`mission.uploaded`, `mission.started`, `mission.item_reached`, `mission.paused`, `mission.resumed`, `mission.completed`, `mission.aborted`, `mission.failed` (attributes: `upload_id`, `mission_id`, `version`). Also: `watchdog.tripped`, `lease.lost`, `lease.expired`, `command.ACK_STATUS_*`, `takeoff.completed`, `landed`, `rtl.arrived`, `battery.depleted`, `estop.engaged`, `rc.takeover`, `parameter.changed`.

## Versioning

- The package is `orgcs.urp.v1`. `buf breaking` (FILE) runs in CI to catch breaking changes.
- Versions look like `MAJOR.MINOR`. The server currently speaks `1.0` (`urp.SchemaVersion`).
- **Announce must declare** `RobotIdentity.min_protocol` and `max_protocol`. If the adapter leaves them empty, the edge agent fills in its own version, since the agent encodes every URP frame.
- A robot is compatible when its `[min, max]` range contains the server's major version. The same major is always compatible, because a major version only ever gains fields (`buf breaking` checks this).
- Incompatible announces (wrong major, missing range, bad format, `min > max`) are ignored and the registry does not change. Fleet writes a `fleet.announce` audit entry with outcome `DENIED`, including the robot's declared range, at most once per minute per robot. Metric `announce{result="incompatible"}`.
- Frames whose `header.schema_version` major differs from the server's are refused as malformed. An empty header version is still accepted for older agents.
- Adding fields is compatible. Changing the meaning of a field or the checksum encoding needs a v2.

## Authenticated Manual input continuation (2026-11-26)

The `WEB_RC_EXCLUSIVE` path preserves a browser input UUID, BEGIN/END, captured receiver epoch, client sample sequence and original expiry in VelocitySetpoint. Guard checks both per-lease envelope order and per-input sample order. Existing Control leases remain the only lease service. Legacy profiles remain compatible; missing new metadata under the corrected Web policy fails closed.

Firmware delivery uses a separate authenticated AMA1 TUNNEL plus dedicated queued uORB data, not the legacy shared debug-array topic. Grant and nominal motion are atomic, and absolute receiver-clock deadlines cannot restart at packet receipt. An authenticated exactly neutral readiness source can satisfy PX4's normal manual-source interface but cannot activate the motion provider. Physical RC evidence is independent. [Full protocol/clock/source limits and pinned candidate](../reports/2026-11-26-manual-authority-candidate.md).
