# Hazard analysis — UGV PX4 (Stage 8)

| | |
|---|---|
| **Phạm vi** | UGV dùng Pixhawk + PX4 (airframe rover), nối với GCS qua edge agent `orgcs-edge` và adapter `mavlink` |
| **Giai đoạn hiện tại** | **8a: chỉ đọc telemetry.** GCS không gửi gì xuống autopilot |
| **Phiên bản** | 2026-11-14, bản đầu. Cập nhật sau mỗi buổi thử ([§6](#6-nhật-ký-thử-nghiệm)) |
| **Người chịu trách nhiệm an toàn tại hiện trường** | [điền] |
| **Người phê duyệt chuyển giai đoạn** | [điền] |

Tài liệu này là điều kiện bắt buộc của plan §11.5 và §13 Stage 8. Nó **bổ sung** cho [`SAFETY_BOUNDARY.md`](../SAFETY_BOUNDARY.md) (các bất biến phần mềm), không thay thế. Không bật bất kỳ khả năng điều khiển nào cho robot thật khi chưa có chữ ký ở [§5](#5-cổng-chuyển-giai-đoạn).

## 1. Thông số xe và vùng vận hành

| Thông số | Giá trị |
|---|---|
| Robot ID | `ugv-201` |
| Khung xe, khối lượng | [điền] |
| Tốc độ tối đa phần cứng / giới hạn cho phép khi thử | [điền] m/s / [điền] m/s |
| Vùng thử | [điền: địa điểm, kích thước, vật cản, người qua lại] |
| E-stop vật lý | [điền: loại công tắc ngắt nguồn động cơ, vị trí trên xe] |
| RC kill switch | [điền: kênh RC, PX4 `RC_MAP_KILL_SW` / `MAN_KILL`] |
| Failsafe mất RC (`NAV_RCL_ACT`, `COM_RC_LOSS_T`) | [điền] |
| Failsafe mất GCS (`NAV_DLL_ACT`) | [điền]. Giai đoạn 8a không phụ thuộc vào cài đặt này, xem H3 |
| Failsafe pin (`BAT_LOW_THR`, `BAT_CRIT_THR`, `COM_LOW_BAT_ACT`) | [điền] |
| Geofence PX4 (`GF_ACTION`, `GF_MAX_HOR_DIST`) | [điền] |

## 2. Thang đánh giá

- **Mức độ nghiêm trọng (S):** 1 không đáng kể · 2 hỏng nhẹ thiết bị · 3 hỏng xe hoặc tài sản · 4 người bị thương.
- **Khả năng xảy ra (L):** 1 rất hiếm · 2 hiếm · 3 có thể · 4 thường xuyên.
- **Rủi ro** = S × L. ≥ 8: không được vận hành. 4–6: chỉ vận hành khi đã có biện pháp giảm thiểu và kiểm chứng. ≤ 3: chấp nhận.
- Cột **"còn lại"** là rủi ro sau khi áp dụng biện pháp giảm thiểu.

## 3. Bảng hazard (giai đoạn 8a: chỉ đọc)

| ID | Hazard | Nguyên nhân | S | L | Biện pháp giảm thiểu | Kiểm chứng | Còn lại |
|---|---|---|:-:|:-:|---|---|:-:|
| H1 | Xe chuyển động ngoài ý muốn do lệnh từ GCS | Lỗi phần mềm, operator bấm nhầm, server bị chiếm quyền | 4 | 2 | Adapter không khai báo control capability nào, nên server từ chối cấp lease. Guard ở edge từ chối. Adapter từ chối mọi `Execute`, `ApplySetpoint`, `StoreMission`. Frame duy nhất node MAVLink được phép gửi là HEARTBEAT companion (H3). Không có lệnh, setpoint, ghi tham số hay ghi mission | `TestReadOnlyRefusesEveryControlPath`, `TestWireTransmissions` (kiểm tra trên dây: chỉ có HEARTBEAT), `TestOverUDP`. Diễn tập 2026-11-14: `AcquireLease` → `failed_precondition`, STOP → `REJECTED NOT_SUPPORTED` | 4×1=4 |
| H2 | Operator tưởng nút STOP trên GCS dừng được xe | STOP đúng là dừng được robot giả lập | 4 | 3 | Ở giai đoạn 8a, STOP trả về `REJECTED` với lý do "telemetry-only". **Safety pilot cầm RC và kill switch là phương tiện dừng duy nhất.** Briefing trước buổi thử. UI nên hiện rõ robot read-only (capability rỗng) | Diễn tập: STOP bị từ chối có lý do. Checklist [FIRST_PX4_UGV](../runbooks/FIRST_PX4_UGV.md) bước 0 | 4×1=4 |
| H3 | GCS kích hoạt failsafe của PX4 | PX4 chỉ bật failsafe mất GCS (`NAV_DLL_ACT`) sau khi đã thấy heartbeat của một GCS. Nếu observer gửi heartbeat GCS rồi bị crash thì PX4 sẽ RTL hoặc Hold | 3 | 2 | **Không bao giờ gửi heartbeat GCS.** Trên cổng USB của Pixhawk, PX4 chỉ bật MAVLink sau khi nhận được MAVLink, nên adapter gửi HEARTBEAT 1 Hz khai là máy tính trên xe (`MAV_TYPE_ONBOARD_CONTROLLER`, `MAV_AUTOPILOT_INVALID`, component 191). Kiểu này không tính là GCS cho failsafe mất link. Chế độ `auto` chỉ bật heartbeat trên cổng USB của autopilot. Radio TELEM, UDP, TCP thì không gửi gì. Không có stream request | `TestWireTransmissions`, `TestHeartbeatAuto`, `TestNodeConfig`. Đo trên xe 2026-11-20: chỉ nghe nhận 0 frame, có heartbeat nhận ~375 frame/s | 3×1=3 |
| H3b | Agent dừng hoặc crash, PX4 mất heartbeat companion | Restart service, NUC treo | 2 | 2 | PX4 không có failsafe cho heartbeat companion khi không ở OFFBOARD. Adapter không bao giờ chuyển PX4 sang OFFBOARD (chỉ đọc). Xác nhận lại khi làm 8b (OFFBOARD dùng `COM_OF_LOSS_T` / `COM_OBL_RC_ACT`) | 2026-11-20: dừng agent 15 s khi PX4 đang HOLD, disarm, rồi bật lại: mode vẫn HOLD, không có event failsafe. Chưa thử khi xe đang armed hoặc chạy mission | 2×1=2 |
| H4 | Dữ liệu cũ hiển thị như dữ liệu sống | Rút cáp, PX4 treo, link radio chập chờn | 3 | 3 | Mất heartbeat quá 3 s thì adapter ngừng phát state, server tự đánh dấu `STALE` theo đồng hồ của nó. Vị trí cũ quá 2 s hoặc fix dưới 3D thì `position_valid=false`. Có event `autopilot.link_lost` / `link_restored` | `TestEventsModeArmLinkLoss`, `TestPositionInvalidWithoutFixOrWhenStale`. Diễn tập: FRESH → STALE → FRESH khi rút/cắm lại | 3×1=3 |
| H5 | Vị trí hoặc hướng hiển thị sai | Sai quy ước frame (NED/FRD ↔ ENU/FLU), sai đơn vị (1e7, cm/s, cdeg) | 3 | 2 | Chuyển đổi tập trung ở `urp/frames.go`, có golden test. Test chuyển đổi đầy đủ cho adapter | `TestTelemetryConversion`. **Còn phải** đối chiếu với QGroundControl trên xe thật (FIRST_PX4_UGV bước 6) | 3×2=6 → kiểm chứng ngày thử |
| H6 | Hiển thị telemetry của xe khác | Nhiều system id trên cùng link (radio dùng chung, mavlink-router) | 3 | 2 | Adapter khoá vào autopilot đầu tiên thấy được (component 1), bỏ qua GCS, companion, gimbal. `--mavlink-sysid` để chọn cố định. Cảnh báo `autopilot.vehicle_mismatch` khi airframe không phải rover | `TestNoStateUntilAutopilotSeen`, `TestVehicleMismatchWarns`, `TestTelemetryConversion` (sysid 2 bị bỏ qua) | 3×1=3 |
| H7 | Mạo danh robot hoặc lộ credential | File seed bị chép, mật khẩu yếu, chủ cũ (đã bị xoá) giữ seed | 3 | 2 | nkey riêng từng robot, server chỉ lưu public key. Auth callout của fleet chỉ cấp JWT (hết hạn 1 giờ) cho robot có chủ, đang bật. `RevokeRobotKey`, quarantine, xoá chủ sở hữu → kick kết nối ngay qua system account; xoá chủ thì xoá luôn key. ACL NATS theo từng robot. Seed chmod 600, gitignored | `TestRobotKeyLifecycle`, `TestDeletedMemberRobotIsDisconnected`: kết nối bị cắt < 5 s, reconnect bị `authorization violation`. Nếu kick lỗi: muộn nhất 1 giờ (JWT hết hạn) | 3×1=3 |
| H8 | Edge chạy simulator dưới ID của xe thật | Thiếu hoặc lỗi cấu hình | 3 | 2 | `orgcs-edge run` bắt buộc `--adapter`, không còn mặc định `sim`. Identity của simulator có cờ `simulated` và UI hiện nhãn SIM | Diễn tập: file env lỗi trước đây đã chạy sim. Đã sửa: thiếu adapter thì `fatal` | 3×1=3 |
| H9 | Pin hiển thị sai dẫn tới chạy quá sức | Không cấu hình battery monitor trên PX4 | 2 | 3 | Không có dữ liệu thì `Availability` ≠ AVAILABLE (UI không hiện 0 % giả). Failsafe pin của PX4 là cơ chế chính | `TestPositionInvalidWithoutFixOrWhenStale` (pin chưa có dữ liệu) | 2×2=4 |
| H10 | Mất telemetry vì tranh cổng serial với QGroundControl hoặc Mission V2 bridge | Hai chương trình cùng mở `/dev/ttyACM0` | 1 | 3 | Một cổng chỉ một chương trình. Khi Mission V2 bridge của UGV cần ghi qua USB, đặt `mavlink-router` giữ cổng và chia UDP cho bridge và edge (runbook §7). Việc này cần người phụ trách xe duyệt | Runbook | 1×3=3 |
| H11 | Cáp USB bị giật khi xe chạy | Thử khi xe đang di chuyển | 2 | 3 | Buổi đầu: xe **kê bánh lên** hoặc đứng yên và disarm. Đi dây gọn. Mất link chỉ ảnh hưởng GCS, không ảnh hưởng xe (đang chỉ đọc) | Checklist | 2×1=2 |
| H12 | Xe chạy mất kiểm soát trong buổi thử (độc lập với GCS) | Cấu hình PX4, mất RC | 4 | 2 | Failsafe RC của PX4. Kill switch. Vùng thử có rào hoặc không có người. Bánh kê lên ở buổi đầu | Checklist bước 0. [điền: kiểm tra failsafe RC trước buổi thử] | 4×1=4 |

## 4. Hazard bổ sung khi bật điều khiển (giai đoạn 8b, chưa làm)

Chưa được bật. Phải phân tích và kiểm chứng trên PX4 SITL trước, sau đó trên xe kê bánh, rồi mới tới mặt đất:

| ID | Hazard | Yêu cầu trước khi bật |
|---|---|---|
| C1 | Mất setpoint nhưng xe vẫn chạy | `Hold()` phải chuyển PX4 sang `AUTO.LOITER` bằng `MAV_CMD_DO_SET_MODE` và chờ HEARTBEAT xác nhận. Không chỉ dừng stream OFFBOARD. Cần test SITL cho watchdog, mất mạng, crash agent |
| C2 | PX4 rời OFFBOARD khi mất stream (`COM_OF_LOSS_T`) | Ghi rõ hành vi `COM_OBL_RC_ACT`. Đặt `COM_OF_LOSS_T` ≤ watchdog |
| C3 | Sai frame vận tốc (BODY_NED với FLU) | Golden test với log PX4 thật. Thử trên xe kê bánh |
| C4 | STOP phải thực sự dừng | STOP map sang Hold của PX4 cộng xác nhận mode. Đo độ trễ từ bấm tới khi bánh dừng |
| C5 | Gửi lệnh trong khi RC đang override | Adapter từ chối khi `ControlSource=LOCAL` |
| C6 | Lệch đồng hồ robot | NTP/chrony trên máy chạy edge. Skew > 2 s thì mọi lệnh bị từ chối (fail-safe) |
| C7 | Chạy vượt vùng | Geofence PX4 bật cùng với geofence mission của GCS |
| C8 | Credential | Chuyển sang nkeys/JWT (SECURITY.md) |

### 4.1 Mission PX4 (8b-mission, đã làm trong code, mặc định TẮT)

Chỉ bật khi `ORGCS_EDGE_MAVLINK_CONTROL=mission`. Mặc định `off`: adapter không ghi gì ngoài heartbeat companion (`TestControlOffDeclaresNothingAndWritesNothing`). Kể cả khi bật: **không arm, không setpoint vận tốc, không ghi parameter**. Lệnh duy nhất gửi xuống PX4: giao thức mission, `DO_SET_MODE` sang `AUTO.MISSION` hoặc `AUTO.LOITER`, `MISSION_START`.

| ID | Hazard | Biện pháp | Test |
|---|---|---|---|
| C-M1 | Chạy nhầm mission (bản cũ, của robot khác, bị sửa) | Upload xong đọc lại toàn bộ từ PX4, so từng item. Chỉ khi khớp mới trả checksum. `MISSION_START` phải có đúng mission id, version, checksum đang lưu trên PX4. Request id chống upload/lệnh trùng. Mỗi robot một chủ, lệnh chỉ tới đúng `robot.<id>` | `TestMissionRoundTrip`, `TestIssueCommandIsIdempotent`, `TestUploadIsIdempotent` |
| C-M2 | Upload bị ngắt giữa chừng (mất link, PX4 báo lỗi, không trả lời) | Mọi lỗi → upload thất bại, xoá checksum đã lưu. Start sau đó bị từ chối ("no mission stored"). Timeout 1,5 s mỗi item, tổng ≤ 10 s | `TestUploadInterruptedLeavesNoFalseChecksum` (lỗi ở item 2; im lặng sau item 1) |
| C-M3 | RC manual phải thắng mọi lệnh từ xa | Luật kênh RC (`ORGCS_EDGE_RC_MANUAL`, vd `ch5<1300&&ch8>1700`). Khi khớp: OperatingMode = MANUAL, edge từ chối Mission/AI và MISSION_START/RESUME ("RC manual mode is active"). Hold/STOP/Pause **không bao giờ** đổi mode khi RC đang lái hoặc PX4 không ở mode AUTO. RC cũ hơn 1 s = stale → không báo MANUAL (IDLE). Chọn MANUAL từ web bị từ chối | `TestRCManualMode`, `TestRCStaleIsNotManual`, `TestAgentRefusesMissionWhileManual`, `TestMissionRefusedWhenManualOrDisarmed`, `TestOperatingModeFlow` |
| C-M4 | GCS, mạng hoặc edge chết khi đang chạy mission | PX4 **tiếp tục** mission đã nạp (đó là thiết kế của PX4). Cách dừng: RC (gạt về manual / kill switch). Mất lease hoặc watchdog → edge chuyển `AUTO.LOITER` nếu edge còn sống. Heartbeat companion (`MAV_TYPE_ONBOARD_CONTROLLER`) **không** kích hoạt failsafe mất link GCS (`NAV_DLL_ACT`) của PX4, nên mất GCS không làm xe RTL. Safety pilot cầm RC suốt thời gian chạy | Diễn tập trên xe kê bánh (§5) |
| C-M5 | Đổi mode khi xe đang chạy | `SET_OPERATING_MODE` cần lease + `confirmed`. Chọn IDLE khi mission đang chạy → `AUTO.LOITER` (dừng tại chỗ), chờ HEARTBEAT xác nhận ≤ 2 s, nếu không → FAILED. AI → NOT_SUPPORTED | `TestOperatingModeFlow`, `TestMissionRoundTrip` (pause/resume) |
| C-M6 | Hai người cùng điều khiển | Lease độc quyền mỗi robot. Chỉ chủ và người được chia sẻ DRIVE mới lấy được lease. Mất quyền → lease bị thu hồi. Admin không lái được | `TestOwnership`, stress `lease` (20 người tranh 1 robot: đúng 1), `isolation` |

## 5. Cổng chuyển giai đoạn

| Chuyển | Điều kiện | Ký |
|---|---|---|
| → 8a (chỉ đọc) trên xe thật | Bảng §3 không còn mục ≥ 8. Đã điền §1. Đã briefing safety pilot | [điền] |
| 8a → 8b (STOP/Hold thật) | Thoả C1, C4, C5. Test SITL pass. Có review độc lập (CONTRIBUTING) | [điền] |
| 8b → teleop | Thoả C2, C3, C6, C7. Thử trên xe kê bánh rồi trên vùng có rào. Có phê duyệt vận hành bằng văn bản | [điền] |
| → mission tự hành (8b-mission) | Đã có trong code: §4.1 C-M1…C-M6, test SITL (fake-px4) đạt. Trên xe thật phải đánh dấu đủ danh sách §5.1, **do người vận hành tại chỗ ký** | [điền] |

### 5.1 Checklist bật mission trên xe thật (chỉ người vận hành tại chỗ đánh dấu)

Làm theo thứ tự. Bước nào không đạt thì dừng, đặt lại `ORGCS_EDGE_MAVLINK_CONTROL=off`.

- [ ] Kê bánh xe khỏi mặt đất. Thử kill switch và RC: xe dừng ngay.
- [ ] Đo luật RC manual trên chính xe này: ghi giá trị µs của các kênh ở vị trí manual và vị trí auto (vd CH5 = ____ / ____, CH8 = ____ / ____). Đặt `ORGCS_EDGE_RC_MANUAL` theo số đo. Trên GCS, gạt công tắc thấy mode bar đổi MANUAL ↔ IDLE trong ≤ 1 s.
- [ ] Upload mission từ GCS, rồi mở QGroundControl (Plan → Download): đúng số điểm, đúng toạ độ, đúng thứ tự, cuối là RTL.
- [ ] Bánh vẫn kê: Start → bánh quay theo AUTO.MISSION. Pause → dừng (LOITER). Gạt RC sang manual giữa chừng → RC lái được ngay, GCS báo MANUAL, Start/Resume bị từ chối.
- [ ] Tắt GCS/mạng khi đang chạy (bánh kê): ghi lại PX4 làm gì (dự kiến: tiếp tục mission). Dừng bằng RC.
- [ ] Chạy trên mặt đất ở khu vực trống, có người cầm RC, mission ngắn (≤ 3 điểm, ≤ 20 m), tốc độ ≤ 1 m/s.


## 6. Nhật ký thử nghiệm

| Ngày | Giai đoạn | Kết quả | Phát hiện / hành động |
|---|---|---|---|
| 2026-11-14 | Diễn tập không phần cứng (`fake-px4`) | Đạt | File env vỡ với tên có dấu ngoặc làm agent chạy sim (đã sửa, H8). Mất link vẫn báo FRESH (đã sửa, H4) |
| 2026-11-15 | 8a trên xe thật, trong nhà, bánh kê (Pixhawk 6X, PX4 rover, radio SiK trên TELEM1 → NUC, agent trên NUC qua Wi‑Fi) | T1–T6 đạt. T7–T10 chưa làm (cần ngoài trời, có GPS) | USB của Pixhawk không phát MAVLink khi chỉ nghe (firmware không có `SYS_USB_AUTO`), nên dùng TELEM1. Lần rút/cắm radio đầu tiên, agent mở lại cổng nhưng không nhận frame nào (1 trên 3 lần). Đã thêm cơ chế mở lại cổng serial sau 8 s không có frame, chưa kích hoạt lại được trên phần cứng. Pin: PX4 không gửi số đo (chưa cấu hình battery monitor). Sau khi máy GCS khởi động lại, NATS không tự chạy lại: `docker kill -s HUP` trong script enroll đánh dấu container là đã dừng thủ công (đã sửa, reload bằng `exec`). Edge cài thành systemd service trên NUC |
| 2026-11-20 | 8a: chuyển kết nối Pixhawk ↔ NUC sang **USB** (`usb-Auterion_PX4_FMU_v6X.x_0-if00`), không dùng radio | Đạt trong nhà | Đo trên phần cứng: chỉ nghe thì 0 frame, gửi HEARTBEAT companion thì khoảng 375 frame/s. Adapter thêm chế độ heartbeat companion (H3, H3b). Telemetry lên GCS FRESH: mode HOLD, heading 76°, attitude, GPS invalid (trong nhà). Agent dùng khoảng 2 % một core, 19 MB RAM. Robot kết nối NATS bằng nkey + TLS |
| 2026-11-20 | 8b-mission SITL: `fake-px4` + edge `--mavlink-control mission` trên dev stack, robot `px4-sitl` (key qua auth callout) | Đạt | Start khi IDLE bị từ chối ("select Mission mode first"). AI bị từ chối. Upload ACKNOWLEDGED (đọc lại khớp). Start → AUTO, item 0→1→2→3/4, COMPLETED, upload COMPLETED. Unit: upload hỏng không để lại checksum, RC manual chặn start, Hold không đụng tới RC |
| [điền] | 8a ngoài trời: T7–T10 | | |
| [điền] | 8b-mission trên xe thật, bánh kê (§5.1) | | |
