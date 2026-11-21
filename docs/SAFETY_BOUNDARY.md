# Ranh giới an toàn điều khiển (Safety Boundary)

> Phạm vi hiện tại: simulator có điều khiển, và UGV PX4 thật ở chế độ **chỉ đọc** (adapter `mavlink` không gửi frame nào xuống autopilot, kể cả STOP). Không điều khiển actuator thật cho tới khi qua các cổng trong [`safety/HAZARD_ANALYSIS.md`](safety/HAZARD_ANALYSIS.md) §5 và có phê duyệt vận hành cho từng robot (plan §11.5, §13 Stage 8).
>
> STOP trên web là **lệnh phần mềm qua mạng**. Nó **không thay thế** E-stop vật lý và không thay thế operator có mặt tại hiện trường.

## 1. Bất biến (plan §14.2) và nơi thực thi

| # | Bất biến | Server (control) | Edge (agent) | Bằng chứng |
|---|---|---|---|---|
| I1 | Mỗi robot có tối đa 1 lease còn hiệu lực | PK `active_leases(robot_id)` + upsert có điều kiện | Guard chỉ giữ 1 lease, lease mới thay lease cũ thì báo "lost" và HOLD | `TestEndToEnd/lease_is_exclusive`, `TestGuardLeaseRevokeAndSupersede` |
| I2 | Lệnh không có lease bị từ chối (trừ STOP) | `nextSequence` kiểm tra lease, operator, hạn | `NO_LEASE`, `LEASE_MISMATCH` | `TestGuardRejections`, e2e `forged commands` |
| I3 | Lệnh quá hạn không bao giờ được thực thi | TTL setpoint 300 ms, lệnh 3 s | `expires_at`, skew ≤ 2 s, lease tính theo đồng hồ monotonic | `TestGuardRejections/expired*`, e2e `stale` |
| I4 | Không replay hoặc đảo thứ tự | sequence tăng atomic theo lease | `seq > last`, lệnh bị từ chối không làm tăng seq | `TestGuardRejectsReplayAndReorder`, e2e `replay` |
| I5 | Mất setpoint thì robot dừng | — | watchdog 50 Hz, hạn = min(ttl, `setpoint_timeout_ms`) → `Hold()` | e2e `teleop and watchdog`, unit sim |
| I6 | Lease kết thúc thì robot dừng | phát REVOKE khi release/revoke/expire | `failSafe` khi lease mất hoặc hết hạn | e2e `lease release` |
| I7 | Giá trị vượt giới hạn bị từ chối, không clamp | `checkSetpoint` | `checkVelocity` | `TestCheckSetpoint`, `TestGuardRejections/out_of_bounds` |
| I8 | Admin không bỏ qua được safety | admin không có `control.lease/command` | edge không phân biệt role | `TestRoleMatrix` |
| I9 | "Đã gửi" khác "đã thực thi" | `SENT → ACCEPTED → APPLIED` | adapter trả `Accepted` hoặc `Applied` | `TestStatusFromAck` |
| I10 | Mất server không làm robot chạy lệnh cũ mãi | — | watchdog chỉ dựa trên đồng hồ local. Không có reconnect buffer | thiết kế + I5 |
| I11 | Setpoint không bao giờ đi qua JetStream | chỉ dùng `nc.Publish` (Core) | — | ADR-004, review code |

## 2. STOP_MOTION — ngoại lệ có chủ đích

STOP **không cần lease**, không cần xác nhận, được chấp nhận ở mọi mode và kể cả khi E-stop đang bật. Lý do: lệnh này chỉ làm **giảm** rủi ro. Một operator khác, hoặc maintainer, phải dừng được robot ngay cả khi người giữ lease mất liên lạc.

STOP vẫn bị từ chối nếu đã hết hạn (`expires_at`). Lệnh STOP cũ phát lại muộn không có giá trị an toàn và là dấu hiệu bị replay.

Quyền `control.stop` thuộc về operator, maintainer và admin. Viewer và researcher không có quyền này.

## 3. Lệnh nguy hiểm

`ARM`, `TAKEOFF`, `MISSION_START`, `SET_MODE`, `RETURN_HOME` cần `confirmed=true` (UI hiện dialog xác nhận). Đây chỉ là rào cản UX. Mọi kiểm tra precondition vẫn chạy ở server và edge (ví dụ: UAV không được disarm khi đang bay, mission start phải khớp checksum đã lưu, ARM cần pin ≥ 10 %).

## 4. Hành vi khi mất liên lạc

| Tình huống | Hành vi edge (simulator) | Ghi chú cho robot thật |
|---|---|---|
| Ngừng nhận setpoint (> TTL) | `Hold()`: lệnh về 0, mode HOLD, mission đang chạy thì PAUSED | Adapter MAVLink phải chủ động chuyển mode hold/loiter, không chỉ ngừng gửi |
| Mất mạng tới server | Như trên. Telemetry lúc offline bị bỏ | Hành vi on-link-loss là **hợp đồng riêng theo loại xe** (plan §11.3) |
| Lease bị revoke hoặc hết hạn khi đang teleop | HOLD + event `lease.lost` / `lease.expired` | |
| Mission tự hành đang chạy, operator nhả lease | **Mission vẫn chạy tiếp** (autonomy không cần lease). Dừng bằng STOP hoặc `MissionAbort` | Quyết định cần review cho từng robot thật (plan §17.1) |
| Pin cạn | Sim: HOLD (UAV: LAND) + event `battery.depleted` CRITICAL | Failsafe của autopilot được ưu tiên |
| Agent tắt | `Hold("agent shutting down")` | |

## 5. Ghi nhận và audit

- Mọi lệnh rời rạc được lưu trong `control.commands`, kèm trạng thái cuối và lý do từ chối. Mỗi lệnh có audit entry, gồm cả lệnh bị DENIED.
- Setpoint không lưu từng bản (10–20 Hz). Thay vào đó có metric `orgcs_control_commands_total{kind="COMMAND_KIND_VELOCITY_SETPOINT"}`, và rejection từ edge được stream qua `WatchControl`. Lease acquire/release/revoke/expire đều được audit.
- Robot phát event `command.*`, `watchdog.tripped`, `lease.*`, lưu vào `audit.robot_events`.

## 6. Checklist trước khi điều khiển robot thật (chưa làm)

- [~] Hazard analysis cho từng robot: vận tốc tối đa, vùng hoạt động, failsafe local, E-stop vật lý, người chịu trách nhiệm tại hiện trường. Bản đầu cho `ugv-201`: [`safety/HAZARD_ANALYSIS.md`](safety/HAZARD_ANALYSIS.md), còn các mục `[điền]`.
- [ ] Adapter thật triển khai `Hold()` bằng cơ chế của autopilot. Test trên SITL và HIL.
- [ ] Kiểm tra frame (FLU/FRD, ENU/NED) bằng log thật, đối chiếu với golden test.
- [ ] Đồng bộ thời gian (NTP/chrony) trên robot. Skew > 2 s sẽ làm mọi lệnh bị từ chối (fail-safe).
- [ ] NATS credential của robot dùng nkeys/JWT, không dùng mật khẩu dev.
- [ ] Phê duyệt vận hành bằng văn bản (plan §11.5).
