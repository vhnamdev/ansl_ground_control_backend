# Danh mục chức năng của Ground Control Station (GCS)

Ngày tạo: 2026-11-30

Tài liệu này liệt kê các chức năng người dùng và chức năng hệ thống mà GCS hiện có, được đối chiếu trực tiếp với mã nguồn (`frontend/src`, `proto/orgcs`, `backend/internal`, `backend/cmd`, `deploy`, `scripts`, `Makefile`) chứ không chỉ dựa vào tài liệu. Mỗi mục ghi: tên chức năng — mô tả ngắn — vị trí (UI và/hoặc RPC/đường dẫn file). Các mục chỉ có ở backend (chưa có UI), chỉ hoàn thiện một phần hoặc nằm sau cờ cấu hình được đánh dấu rõ. Tên API/định danh giữ nguyên tiếng Anh. Về an toàn, xem thêm `docs/MANUAL_AUTHORITY.md`, `docs/MANUAL_CONTROL.md`, `docs/SAFETY_BOUNDARY.md`, `docs/ARCHITECTURE.md` (không sao chép lại ở đây). Một số tài liệu đó ghi rõ chưa triển khai/chưa nghiệm thu thực địa; tài liệu này chỉ mô tả những gì mã nguồn có.

Quy ước: **[UI]** có giao diện; **[Backend]** chỉ có RPC/dịch vụ, frontend chưa gọi; **[Cờ]** phụ thuộc cấu hình; **[Một phần]** chưa hoàn chỉnh.

Các dịch vụ backend (`backend/cmd/orgcs/main.go`): `fleet`, `users`, `telemetry`, `mission`, `control`, `media`, `audit`; chạy gộp bằng `orgcs all` hoặc từng dịch vụ riêng.

---

## 1. Đăng nhập, người dùng & phân quyền

- Đăng nhập OIDC (Keycloak, PKCE) — đăng nhập/đăng xuất, tự gia hạn token im lặng, trang callback — [UI] `frontend/src/lib/backend/auth.ts`, `src/app/auth/callback/page.tsx`, `components/backend/connection.tsx`.
- Chế độ dev auth (`Bearer dev:<user>`) — bỏ qua Keycloak khi phát triển; bị cấm khi `ORGCS_ENV=production` — [Cờ] `ORGCS_AUTH_MODE=dev`, `backend/internal/platform/config/config.go`, `make run-backend-devauth`.
- Chế độ demo (mock) — khi chưa đăng nhập, bấm "Explore demo data" để dùng dữ liệu mô phỏng và simulator ngay trên trình duyệt — [UI] `components/backend/connection.tsx`, `lib/store.ts`.
- `GetMe` — trả principal, vai trò (admin/member/viewer), quyền đã làm phẳng để UI ẩn/hiện chức năng; server vẫn kiểm tra lại mọi quyền — `IdentityService`, `lib/backend/store.ts`.
- Ma trận vai trò — admin quản lý người và đội xe (không nhận lease), member sở hữu và lái robot của mình, viewer chỉ xem — `backend/internal/platform/auth/principal.go`.
- `ListUsers` — danh sách tài khoản — [UI] `components/backend/users.tsx` (mục "Users").
- `CreateUser` — admin tạo tài khoản member/viewer với mật khẩu đặt tay (>= 12 ký tự), bắt buộc có email; không tạo được admin qua API — [UI] `users.tsx`.
- `DeleteUser` — xóa member/viewer; robot của member bị cách ly, mất chủ và mất khóa NATS; yêu cầu gõ lại username để xác nhận — [UI] `users.tsx`.
- `ResetPassword` — admin đặt lại mật khẩu (có thể bắt đổi ở lần đăng nhập sau), ghi lý do vào audit — [UI] `users.tsx`.
- `RequestPasswordReset` — "Forgot password?": RPC duy nhất không cần xác thực, luôn trả lời giống nhau để chống dò tài khoản — [UI] `connection.tsx`.
- `ListPasswordResetRequests` / `DecidePasswordReset` — admin duyệt hoặc từ chối; khi duyệt, người dùng nhận email liên kết tự đặt mật khẩu mới, GCS không nhìn thấy mật khẩu — [UI] `users.tsx`; email dev qua Mailpit.
- `GetMyPreferences` / `UpdateMyPreferences` — ngôn ngữ ưa thích và cờ hoàn tất hướng dẫn, gắn với chủ thể đã xác thực — [UI] `lib/user-preferences.ts`, `components/onboarding.tsx` (có dự phòng localStorage).
- Giới hạn tần suất theo IP (token bucket + giới hạn số request đồng thời, trả 429) — hệ thống `backend/internal/platform/ratelimit/ratelimit.go`.

## 2. Đội robot (Fleet) & quyền sở hữu

- `ListRobots` / `WatchFleet` — danh sách robot nhìn thấy được và luồng thay đổi (kết nối, sửa registry); cập nhật tức thời — [UI] `components/fleet-panel.tsx`, `components/backend/runtime.tsx`.
- `GetRobot` — lấy một robot — [Backend] frontend chưa gọi.
- Trạng thái kết nối ONLINE/STALE/OFFLINE tính từ heartbeat theo đồng hồ server (mặc định stale 3 s, offline 10 s) — hệ thống `backend/internal/services/fleet/liveness.go`, `ORGCS_FLEET_STALE_AFTER`, `ORGCS_FLEET_OFFLINE_AFTER`.
- `RegisterRobot` — thành viên tạo bản ghi robot và trở thành chủ — [UI] `components/backend/robot-form.tsx`.
- `UpdateRobot` — sửa tên, model, loại phương tiện — [UI] `robot-form.tsx`, `components/robot-connection.tsx`.
- `SetRobotEnabled` — admin/maintainer cách ly (quarantine) hoặc bật lại robot, có lý do ghi audit — [UI] `components/backend/robot-insights.tsx` (RobotAdmin).
- `ShareRobot` / `UnshareRobot` — chủ chia sẻ quyền xem hoặc quyền lái (chỉ member) cho người khác — [UI] `components/backend/ownership.tsx`.
- `TransferRobot` — admin chuyển robot cho member khác — [UI] `ownership.tsx`.
- `SetRobotKey` / `RevokeRobotKey` — đăng ký/thu hồi public nkey NATS của robot; thu hồi sẽ ngắt kết nối — [UI] `ownership.tsx`, `robot-setup.tsx`.
- `CreateEnrollmentCode` — mã ghi danh dùng một lần, hiệu lực 10 phút, kèm lệnh sao chép cho máy robot — [UI] `components/backend/robot-setup.tsx`.
- `Enroll` (`EnrollmentService`) — RPC công khai thứ hai không cần xác thực, robot đổi mã lấy cấu hình ghi danh — dùng bởi `orgcs-edge enroll`; có giới hạn tần suất (`enrollment_rate_limit_test.go`).
- Trình hướng dẫn thiết lập robot (Robot setup wizard) — các bước kết nối Edge, kiểm tra dữ liệu trực tiếp, danh sách sẵn sàng; không gửi lệnh điều khiển (ngoại lệ duy nhất: bước Compass calibration) — [UI] `robot-setup.tsx`. Đã có bước Direction check và Test drive (chỉ đọc telemetry, người vận hành tự lái bằng Manual/RC, không gửi lệnh; có thể bỏ qua). Compass calibration đã có (PX4/MAVLink có bật điều khiển; `compass-calibration.tsx`): tích xác nhận, lấy lease, gửi `COMPASS_CALIBRATION` (start/cancel) — `MAV_CMD_PREFLIGHT_CALIBRATION` param2=1, hủy = tất cả param 0; chỉ khi DISARMED và Idle; tiến độ từ sự kiện `calibration.*` (STATUSTEXT `[cal]`); có thể bỏ qua. Chưa kiểm chứng trên PX4 thật.
- Hộp thoại kết nối robot (Edge Gateway / simulator) — thêm robot demo hoặc kết nối simulator — [UI] `components/robot-connection.tsx`.
- NATS auth callout — chỉ nhận robot theo nkey đã đăng ký, đá robot bị thu hồi/cách ly — hệ thống `backend/internal/services/fleet/authcallout.go`.
- Sổ đăng ký robot (Robot registry) và Overview — tìm kiếm, lọc theo loại, xuất danh sách — [UI] `components/workspace-views.tsx`.
- Khả năng robot (Robot capabilities) — hiển thị lệnh, telemetry, cảm biến, camera, mission, watchdog, geofence, giới hạn quay vòng mà robot khai báo — [UI] `components/backend/robot-capabilities.tsx`, `lib/robot-contract.ts`.
- Cấu hình dạng module: `GetRobotConfiguration`, `ValidateRobotConfiguration`, `SaveRobotConfiguration`, `ListRobotConfigurationRevisions`, `RestoreRobotConfiguration` — lưu cấu hình mong muốn có phiên bản (module telemetry: tần suất tối đa, cửa sổ lịch sử; mission: tốc độ mặc định, bán kính chấp nhận; camera: camera ưu tiên); nhập/xuất JSON (<= 64 KiB); khôi phục thành revision mới — [UI] `components/backend/robot-configuration.tsx`. **Khi lưu, backend đẩy revision xuống Edge** (`robot.<id>.config.apply`); Edge lưu nguyên tử vào `ORGCS_EDGE_CONFIG_STATE` (mặc định `/var/lib/orgcs/robot-config.pb`), áp dụng phần an toàn (tần suất telemetry, tốc độ mission mặc định — chỉ kẹp xuống, không nới giới hạn của Edge; camera chờ khởi động lại) rồi ack `config.ack`; Edge báo `applied_config_revision` trong announce để robot offline được bù revision mới nhất khi kết nối lại; UI hiển thị "Applied on robot" so với revision đã lưu; chỉ chủ robot được sửa.

## 3. Bản đồ & giám sát (Live operations)

- Bản đồ vận hành MapLibre — hiển thị robot, đường đã đi (Driven path), lớp bản đồ (Street/Satellite/Blueprint...), zoom, reset hướng bắc — [UI] `components/operations-map.tsx`.
- Bản đồ tự lưu trữ (self-hosted) — Martin (`tiles`) + gói PMTiles, style sáng/tối qua gateway; có thể trỏ đến nguồn khác bằng `NEXT_PUBLIC_MAP_STYLE_URL`/`NEXT_PUBLIC_MAP_TILE_URL`/`NEXT_PUBLIC_MAP_SATELLITE_URL` — `deploy/caddy/routes.caddy`, `scripts/fetch-tiles.sh`, `lib/geographic-map.ts`.
- Theo dõi robot đang chọn (Follow / Center selected robot) — [UI] `components/use-map-tracking.ts`, `operations-map.tsx`.
- Thẻ robot trên bản đồ — vệ tinh GNSS, sự kiện gần nhất, chọn nhanh — [UI] `components/backend/map-robot-cards.tsx`.
- Bố cục panel bản đồ kéo thả, đặt lại bố cục, lớp phủ (overlays) — [UI] `components/map-workspace-panels.tsx`, `components/use-draggable-overlay.ts`, `lib/map-panel-layout.ts`.
- Vẽ/kéo waypoint và geofence trên bản đồ — [UI] `operations-map.tsx` (Add waypoints, tối đa 100 điểm trong geofence).
- Vị trí mission được tải về hiển thị lên bản đồ — [UI] `operations-map.tsx` (gọi `GetMissionVersion`).
- Overview — tổng quan trạng thái mọi robot nhìn thấy được — [UI] `components/backend/panels.tsx` (`BackendOverview`), `workspace-views.tsx`.
- Trang "Fly/Drive dashboard" — sức khỏe phương tiện, tư thế Euler, CPU/RAM/nhiệt độ, mất gói, uptime, độ tươi telemetry — [UI] `components/fly-drive-dashboard.tsx`.
- Bản đồ cục bộ không GPS (SLAM) — **chưa có**, xem phần giới hạn.

## 4. Telemetry

- `GetLatestStates` — ảnh chụp trạng thái mới nhất của mọi robot — `TelemetryService`, `lib/backend/store.ts`.
- `WatchTelemetry` — luồng trực tiếp: gửi snapshot đầu, cập nhật giới hạn `max_rate_hz` mỗi robot (mặc định 10 Hz, tối đa 50) và chuyển trạng thái tươi/cũ ngay cả khi không có dữ liệu mới — [UI] `components/backend/runtime.tsx`.
- Độ tươi dữ liệu FRESH/STALE/OFFLINE — server tính tuổi dữ liệu; UI coi là tươi khi < 2 s — `lib/backend/telemetry-freshness.ts`, `ORGCS_TELEMETRY_STALE_AFTER`.
- Bảng telemetry — pin, GNSS (số vệ tinh, độ chính xác), tốc độ mặt đất, hướng, độ cao, chất lượng tín hiệu, trạng thái kết nối — [UI] `components/backend/panels.tsx` (`BackendTelemetryPanel`), `components/telemetry-panel.tsx` (bản demo).
- Loại dữ liệu theo phương tiện: `UgvState`, `UsvState`, `UavState` (LandedState), telemetry kind GPS/IMU/BATTERY/ODOMETRY/ALTITUDE/HYDRO — `proto/orgcs/urp/v1/state.proto`, `identity.proto`.
- Giá trị tham số tinh chỉnh `RobotState.parameters` — hiển thị và sửa ở mục 5 — `state.proto`.
- Lịch sử: `GetStateHistory` — truy vấn mẫu trạng thái, server giảm mẫu đều (mặc định 2000, tối đa 10000 điểm); lưu 30 ngày mặc định (`ORGCS_TELEMETRY_RETENTION_DAYS`) — [UI] `lib/backend/store.ts` (`loadHistory`), `robot-insights.tsx` (Recorded telemetry).
- Cửa sổ lịch sử và tần suất theo cấu hình robot — `lib/gcs-preferences.ts`.
- Heartbeat/Health — `HealthReport` ~1 Hz: CPU, RAM, nhiệt độ, `LinkMetrics` (RTT, mất gói, RSSI), trạng thái adapter, sức khỏe cảm biến, uptime — `proto/orgcs/urp/v1/health.proto`, `backend/internal/edge/agent/host_metrics.go`, `probe_window.go`.

## 5. Điều khiển: lease, Manual / Mission / AI, Arm

- `AcquireLease` / `RenewLease` / `ReleaseLease` / `GetLease` — lease điều khiển độc quyền, gia hạn mỗi ttl/3 (mặc định 10 s, tối đa 60 s) — [UI] `components/backend/control.tsx`, `lib/backend/teleop.ts`.
- `RevokeLease` — maintainer/admin thu hồi lease người khác, ghi audit, không vượt qua kiểm tra an toàn phía edge — [UI] `robot-insights.tsx` ("Revoke lease").
- `WatchControl` — luồng thay đổi lease và kết quả lệnh của một robot — `components/backend/runtime.tsx`.
- `IssueCommand` — lệnh rời rạc có ACK từ edge, hỗ trợ `request_id` để idempotent, cờ xác nhận cho lệnh nguy hiểm — [UI] `control.tsx`, `mode-bar.tsx`, `mission-run-controls.tsx`, `parameters.tsx`.
- `ListCommands` — lịch sử lệnh — [UI] `components/backend/runtime.tsx`, mục Activity trong `panels.tsx`.
- `SendSetpoint` — setpoint vận tốc fire-and-forget với TTL ngắn, không bao giờ retry — [UI] `lib/backend/teleop.ts`.
- Các loại lệnh URP (`CommandKind`): `VELOCITY_SETPOINT`, `HOLD`, `STOP_MOTION`, `SET_MODE`, `ARM`, `DISARM`, `MISSION_START/PAUSE/RESUME/ABORT`, `RETURN_HOME`, `TAKEOFF`, `LAND`, `SET_OPERATING_MODE`, `SET_PARAMETER` — `proto/orgcs/urp/v1/identity.proto`, `command.proto`. Robot chỉ nhận lệnh nó khai báo trong capability.
- Thanh chế độ vận hành (Operating mode: Idle / Manual / Mission / AI) — chọn chế độ do web quyết định, không bao giờ tự arm; hiển thị RC link (ON/OFF/không rõ/cũ); "Back to Idle" dừng tự hành — [UI] `components/backend/mode-bar.tsx` (`SetOperatingMode`). Mô hình chính sách `OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE` — `lib/manual-authority.ts`. AI chỉ là một chế độ được chọn, chưa có bộ thực thi AI (xem phần giới hạn).
- Nút STOP (`stop_motion`) — luôn chấp nhận không cần lease, ngay cả khi e-stop bật; không thay thế E-stop vật lý — [UI] `control.tsx`, cũng có trên bản đồ.
- Hold, Arm, Disarm, Return home, Takeoff, Land — có hộp thoại xác nhận — [UI] `control.tsx`; Takeoff/Land chỉ hiện khi robot khai báo.
- Đặt chế độ bay PX4 (Set PX4 flight mode, mục nâng cao) — [UI] `control.tsx` (`SET_MODE`).
- Teleop bàn phím (WASD, Space = STOP, Esc = tắt), nút trỏ chuột trên màn hình, phím R để lùi — [UI] `components/backend/teleop-panel.tsx`, `lib/manual-input.ts`.
- Teleop tay cầm (Gamepad API: giữ LB + cần trái, vùng chết 0.15, giới hạn 0.25 m/s và 0.3 rad/s hoặc hẹp hơn nếu robot công bố) — [UI] `components/backend/gamepad-input.tsx`. Chỉ hiện khi robot khai báo capability vận tốc BODY_FLU.
- Phiên nhập một nguồn tại một thời điểm (keyboard/gamepad/pointer loại trừ nhau), dead-man 100 ms gửi, hết hạn mẫu 250 ms, không phát lại khi mất focus/mất lease — [UI] `lib/backend/teleop.ts`.
- Điều khiển độ cao (Hold to ascend/descend) — [UI] `control.tsx`, chỉ khi robot hỗ trợ.
- Quyền điều khiển nhìn thấy được (Control authority, nguồn điều khiển NONE/REMOTE/AUTONOMOUS/LOCAL) — [UI] `control.tsx`, `ControlStatus` trong `state.proto`.
- Xóa trùng lặp bất biến lệnh (idempotency) phía server — `backend/internal/services/control/idempotency.go`.
- Tham số xe (Vehicle parameters) — sửa tham số tinh chỉnh (tốc độ, hệ số quay) khi đã disarm, trong khoảng [min, max] edge cho phép — [UI] `components/backend/parameters.tsx`; edge: `backend/internal/edge/adapters/mavlink/params.go`.
- UAV/USV — mô hình URP và simulator có; adapter thật duy nhất là `mavlink` (PX4), xem mục 14.

## 6. Mission (lập kế hoạch, tải lên, chạy)

- `CreateMission` / `GetMission` / `ListMissions` / `UpdateMission` / `DeleteMission` — bản nháp trên server, `UpdateMission` dùng khóa lạc quan `expected_revision` — [UI] `components/backend/missions.tsx`.
- `ValidateMission` — kiểm tra bản nháp hoặc kế hoạch inline: vị trí, tốc độ, geofence, luật theo loại xe, mã lỗi kiểu `item.out_of_geofence`, `mission.name_required`; tính độ dài và thời gian ước tính — `backend/internal/services/mission/validate.go`. [UI] planner backend gọi RPC (debounce 500 ms và ngay trước khi tải lên), hiển thị lỗi/cảnh báo, độ dài, thời gian ước tính; lỗi mức ERROR chặn nút Upload — `frontend/src/components/backend/missions.tsx`. `PublishMission` vẫn từ chối nếu còn lỗi mức ERROR.
- `PublishMission` — đóng băng bản nháp thành phiên bản bất biến — [UI] `missions.tsx`.
- `ListMissionVersions` / `GetMissionVersion` — lịch sử phiên bản, chọn phiên bản để tải lên — [UI] `missions.tsx`.
- `UploadMission` / `ListUploads` — gửi phiên bản đã publish xuống robot và chờ ACK checksum; trạng thái pending → acknowledged | rejected | timeout — [UI] `missions.tsx` ("Upload to robot", "Upload status").
- `ImportQgcPlan` / `ExportQgcPlan` — nhập/xuất file `.plan` của QGroundControl — [UI] `missions.tsx` ("Import QGC .plan", "Export QGC"); `backend/internal/services/mission/qgc.go`.
- Loại item: `WAYPOINT`, `LOITER`, `TAKEOFF`, `LAND`, `RETURN_HOME`; tốc độ theo từng waypoint, độ cao tương đối home, tùy chọn quay về sau waypoint cuối — [UI] `missions.tsx`.
- Điều khiển chạy mission: Start, Pause, Resume, Abort (có xác nhận); phải ở chế độ Mission và có lease — [UI] `components/backend/mission-run-controls.tsx`, `missions.tsx`.
- Tiến độ mission do robot báo (Waypoint progress) — [UI] `components/mission-progress.tsx`, `lib/mission-progress.ts`.
- Fleet missions — bắt đầu đồng thời nhiều mission đã tải lên, liệt kê lý do bị chặn, "Start all ready", "Stop all", giữ lease xuyên suốt phiên — [UI] `components/backend/fleet-missions.tsx`, `lib/backend/fleet-mission-session.ts`, `mission-readiness.ts`.
- Bản nháp lập kế hoạch lưu trong trình duyệt, xuất/nhập JSON, chạy thử trong simulator — [UI] `components/mission-planner.tsx` (chế độ demo).
- Geofence trong mission — kiểm tra phía server và phía robot nếu robot khai báo — `validate.go`, `RobotCapabilities`.
- Mission PX4 gốc trên edge: tải theo giao thức MAVLink có đọc lại và so khớp, tối đa 200 item, tốc độ thành `DO_CHANGE_SPEED`; start/pause/resume/abort — [Cờ] `ORGCS_EDGE_MAVLINK_CONTROL=mission` (hoặc `mission-v2-velocity`/`manual-v2`) — `backend/internal/edge/adapters/mavlink/mission.go`.

## 7. Camera

- `ListCameras` — danh sách camera các robot nhìn thấy (trạng thái từ health report) — `MediaService`, [UI] `components/backend/camera.tsx`.
- `OpenCameraSession` — cấp token LiveKit chỉ-đăng-ký, ngắn hạn, cho đúng một phòng camera — `backend/internal/services/media/service.go`.
- Xem camera trực tiếp bằng `livekit-client`, chọn camera — [UI] `components/backend/camera.tsx`, `components/map-workspace-panels.tsx`.
- Camera demo tổng hợp (mock) — mẫu test, FOV, trạng thái stale — [UI] `components/camera-panel.tsx`.
- Camera ưu tiên theo cấu hình robot — `robot-configuration.tsx`.
- Phía robot: mỗi camera một tiến trình xuất bản (GStreamer/`lk`/SDK) được khởi động lại với backoff, token publish ngắn hạn lấy qua NATS; video không đi qua agent — `backend/internal/edge/agent/camera.go`, `ORGCS_EDGE_CAMERA_CMD`, `ORGCS_EDGE_CAMERAS` (`id:Tên[:WxH@FPS]`).
- Công cụ `orgcs-camera` — đọc H.264 Annex-B từ stdin và đẩy lên LiveKit với token publish — `backend/cmd/orgcs-camera/main.go`.

## 8. LiDAR

- `WatchLidar` — luồng quét LiDAR 2D (`LidarScan2D`) — `TelemetryService`, `backend/internal/services/telemetry/lidar.go`.
- Hiển thị quét trên canvas, các tầm 5/10/20 m, thu phóng, 12 cung (sector) — [UI] `components/lidar-panel.tsx`.
- Cảnh báo tiệm cận: điểm trong < 1.0 m tô đỏ và hiện "LiDAR proximity alert" cùng khoảng cách gần nhất/phía trước; khung cũ hơn 2 s coi là stale — [UI] `lidar-panel.tsx`. Đây là cảnh báo hiển thị cho người vận hành, không phải bộ tránh vật cản.
- Phía robot: nhận datagram UDP `OL2D` từ cầu nối, xuất bản lên NATS — [Cờ] `ORGCS_EDGE_LIDAR_UDP`, `backend/internal/edge/agent/lidar.go`; cầu nối ROS PointCloud2 → OL2D (lọc theo độ cao và tầm) ở `deploy/edge/orgcs-lidar-bridge.py` (+ `.service`).

## 9. An toàn (lease, guard, quyền thủ công, cổng collision avoidance)

- Edge Guard độc lập với server — kiểm tra từng lệnh theo lease, đồng hồ (lệch tối đa `maxSkew`), tuần tự tăng dần, chế độ, giới hạn, trạng thái xe; backend bị xâm phạm vẫn không ép được robot nhận lệnh hết hạn/phát lại/vượt giới hạn — `backend/internal/edge/agent/guard.go`.
- Lý do từ chối chuẩn hóa (`RejectReason`): NO_LEASE, LEASE_MISMATCH, LEASE_EXPIRED, EXPIRED, STALE_SEQUENCE, OUT_OF_BOUNDS, MODE_MISMATCH, NOT_SUPPORTED, PRECONDITION_FAILED, INVALID, ESTOP_ENGAGED, INTERNAL — `command.proto`.
- Lease theo đồng hồ monotonic cục bộ (thời điểm nhận + ttl), không bị nhảy đồng hồ treo dài — `guard.go`, ADR-007.
- `STOP_MOTION` luôn được nhận — không cần lease, mọi chế độ — `guard.go`.
- Setpoint watchdog phía edge — ngừng nhận setpoint thì Hold, đặt cờ `watchdog_tripped`, phát sự kiện `watchdog.tripped` — `backend/internal/edge/agent/agent.go` (`watchdogLoop`). Mất lease cũng được xử lý cục bộ.
- Cổng RC: khi RC đang ở MANUAL, mọi lệnh tầm xa (kể cả vận tốc) bị từ chối; quy tắc RC dạng `ch5<1300&&ch8>1700` — `backend/internal/edge/rcmode/rcmode.go`, `ORGCS_EDGE_RC_MANUAL`/`_MISSION`/`_AI` (kiểu chọn chế độ bằng cần RC, cũ).
- Quyền thủ công kiểu mới (manual authority, `manual-v2`) — web chọn chế độ, RC ON chặn bàn phím/tay cầm, RC OFF (có bằng chứng tươi) cho phép; RC không rõ/cũ thì chặn; mỗi lần chuyển chế độ vô hiệu hóa quyền nhập cũ — [Cờ] `ORGCS_EDGE_MAVLINK_CONTROL=manual-v2`, chỉ UGV; `backend/internal/urp/manual_authority.go`, `backend/internal/services/control/manual_state.go`, `backend/internal/edge/adapters/mavlink/manual_v2.go`, `lib/manual-authority.ts`. Backend kiểm tra bằng chứng RC từ telemetry trong bộ nhớ, không truy vấn DB mỗi tick. Cần firmware phát `ANSL_RC` (`firmware/manual_v2`); tài liệu nói chưa flash/nghiệm thu thực địa.
- Lùi xe khi manual-v2 — [Cờ] `ORGCS_EDGE_MANUAL_REVERSE=true` (cần firmware khớp); phím R trong UI.
- Cổng collision avoidance (CA) — khi robot có CA, từ chối `MISSION_START` nếu trạng thái CA là INVALID (không có dữ liệu LiDAR) hoặc UNKNOWN (không nhận được trạng thái trong 2 s); chỉ chặn MISSION_START, không chặn manual/stop/hold/disarm — [Cờ] `ORGCS_EDGE_CA_REQUIRED=true` (cổng UDP `ORGCS_EDGE_CA_UDP`, mặc định `127.0.0.1:47801`, datagram `OCA1`), `backend/internal/edge/agent/ca.go`. Trạng thái CA (FORWARD/AVOID_LEFT/AVOID_RIGHT/BLOCKED/INVALID) hiện trong adapter status.
- Vận tốc theo hướng/xe: profile `mission-v2-velocity` (chỉ tiến, quay khi đang chạy, bán kính quay tối thiểu, giới hạn danh định 0.25 m/s, 0.3 rad/s) — [Cờ] `ORGCS_EDGE_MAVLINK_CONTROL=mission-v2-velocity`, `backend/internal/edge/adapters/mavlink/velocity_v2.go`; `Control` kiểm tra thêm phía server (`policy.go`).
- `COMPASS_CALIBRATION` — edge từ chối khi đang armed, khi operating mode không phải Idle hoặc PX4 ở AUTO, và cần lease hợp lệ; trong lúc hiệu chuẩn (đến khi `calibration.done/failed/cancelled`, hủy, hoặc quá 180 s) `ARM`/`MISSION_START`/`MISSION_RESUME` bị từ chối "compass calibration in progress"; `DISARM` và `STOP_MOTION` luôn được nhận — `guard.go`.
- Yêu cầu chọn Mission mode trước khi `MISSION_START`; cấm ghi tham số khi đang armed; kiểm tra `expected_mode`/chế độ cho phép — `guard.go`.
- Thu hồi lease có kiểm toán và quarantine (không lease, chỉ STOP) — `SetRobotEnabled`, `scripts/revoke-robot.sh`.
- Phân tích hiểm họa — `docs/safety/HAZARD_ANALYSIS.md` (tham chiếu).

## 10. Sự kiện, cảnh báo & thông báo

- `ListRobotEvents` — sự kiện robot lưu trữ, lọc theo mức nghiêm trọng (INFO/WARNING/ERROR/CRITICAL) và nhóm (SYSTEM/SAFETY/MISSION/CONTROL/CONNECTION), tải thêm sự kiện cũ — [UI] `robot-insights.tsx` (`RobotEvents`), `panels.tsx` (`BackendEvents`).
- `ListAlerts` / `WatchAlerts` — cảnh báo đang hoạt động, luồng raise/clear/ack — [UI] `panels.tsx` (`BackendAlerts`), `runtime.tsx`.
- `AcknowledgeAlert` — xác nhận đã xem cảnh báo — [UI] `panels.tsx`.
- Luật cảnh báo trên trạng thái robot: `battery.low` (< 25%, xóa > 30%), `battery.critical` (< 10%, xóa > 15%), `gps.invalid` (sau 3 s), `control.watchdog_tripped`, `safety.estop` — `backend/internal/services/audit/rules.go`.
- Cảnh báo kết nối: `link.stale`, `link.offline` — `rules.go` (`connectivityAlert`).
- `ListAuditEntries` — nhật ký kiểm toán chỉ-thêm (ai, làm gì, trên robot nào, kết quả; mã hành động như `control.lease.acquire`, `mission.publish`), lọc tiền tố/robot/hành động, tải thêm — [UI] `panels.tsx` ("Audit trail"); lưu 365 ngày (`ORGCS_AUDIT_RETENTION_DAYS`).
- Xuất nhật ký sự kiện ra JSON (`Export log`) — [UI] `panels.tsx`, `components/ui.tsx` (`downloadJson`).
- Bảng sự kiện bản demo (Activity, tìm kiếm, lọc) — [UI] `components/events-panel.tsx`, `workspace-views.tsx` (`AlertsView`).
- Thông báo toast (thành công/lỗi/cảnh báo/thông tin/đang tải, tối đa 4 cái cùng lúc) — [UI] `components/toaster.tsx`, `lib/toast.ts`.

## 11. Replay & xuất dữ liệu

- Trang Replay (chỉ đọc) — tải lịch sử telemetry độc lập với trạng thái trực tiếp — [UI] `components/replay-page.tsx`, `lib/backend/replay.ts`.
- Thanh thời gian, phát/dừng, tua ±5 s, về đầu/cuối, tốc độ 0.5×/1×/2×/4× — [UI] `components/replay-panel.tsx`, `lib/backend/replay-playback.ts`.
- Bản đồ quỹ đạo lịch sử — [UI] `components/replay-map.tsx`.
- Bảng telemetry lịch sử (vị trí, độ cao, tốc độ, hướng, pin, GPS hợp lệ, thời gian) — [UI] `components/replay-telemetry.tsx`.
- Mission đã gửi (Replay missions) — chồng lớp tuyến mission đã tải lên robot lên bản đồ replay — [UI] `components/backend/replay-missions.tsx` (dùng `ListUploads`, `GetMissionVersion`).
- Xuất CSV — chọn robot, bộ dữ liệu (Telemetry history hoặc Robot events), khoảng thời gian cục bộ, tải theo trang với số dòng đã tải, hủy được; cần quyền xem robot — [UI] `components/backend/csv-export.tsx`, `lib/backend/csv-export.ts` (dùng `GetStateHistory`, `ListRobotEvents`); có trên trang Replay và panel robot.

## 12. Log PX4 (ULog trên xe)

- `ListVehicleLogs` — stream danh sách log PX4 lưu trên xe (mục, kích thước, thời gian, tổng số), edge cắt ở 120 s — [UI] `components/backend/vehicle-logs.tsx`.
- `StartVehicleLogDownload` — bắt đầu tải một log, trả `download_id` — [UI] `vehicle-logs.tsx`.
- `WatchVehicleLogDownload` — stream trạng thái DOWNLOADING/COMPLETE/FAILED/CANCELLED, byte đã nhận/tổng — [UI] `vehicle-logs.tsx` (có nút dừng).
- `GetVehicleLogUrl` — URL tải có hạn (từ object storage SeaweedFS) và tên file — [UI] `vehicle-logs.tsx`.
- Điều kiện: bị vô hiệu khi xe đang armed hoặc robot offline hoặc thiếu quyền; kiểm tra lại quyền chia sẻ trong khi stream mở — `vehicle-logs.tsx`, `backend/internal/services/telemetry/vehicle_logs.go`.
- Phía edge: trả danh sách/tải/hủy qua NATS (`robot.<id>.vlog.*`), kiểm tra `validStreamID`, từ chối khi armed hoặc không hỗ trợ — `backend/internal/edge/agent/logs.go`, `adapters/mavlink/logs.go`. Giao thức: `proto/orgcs/urp/v1/vehicle_log.proto`.
- Script phân tích ULog lái UGV — `scripts/ulog-ugv-steering.py`.

## 13. Giao diện, ngôn ngữ & hướng dẫn

- Tiếng Anh (mặc định), tiếng Hàn (ko) và tiếng Việt (vi) — bảng dịch ở `frontend/src/lib/ko.ts` và `vi.ts` (khóa là chuỗi tiếng Anh, cùng bộ khóa, có unit test kiểm tra), thêm mẫu có tham số; chuỗi thiếu rơi về tiếng Anh; ngôn ngữ lưu ở tùy chọn người dùng (backend chấp nhận en/ko/vi) — [UI] `lib/i18n.ts`, `components/preferences.tsx`.
- Chuyển ngôn ngữ và sáng/tối (Appearance & language) — [UI] `components/preferences.tsx`; ngôn ngữ lưu vào tài khoản qua `UpdateMyPreferences`.
- Hướng dẫn lần đầu (onboarding tour) — các bước: chọn ngôn ngữ, danh sách đội xe, bản đồ trực tiếp, panel robot, Manual/Mission/AI, STOP, Missions, thêm robot đầu tiên; có "Skip tour" — [UI] `components/onboarding.tsx`.
- Cài đặt không gian làm việc (Settings): tần suất làm mới telemetry mock, bật fleet simulator, đơn vị đo (chỉ metric), nguồn dữ liệu — [UI] `workspace-views.tsx` (`SettingsView`).
- Điều hướng: Overview, Live operations, Missions, Robots, Alerts & audit, Users, Replay, Settings — [UI] `components/ground-control.tsx`.
- Tìm kiếm đội xe — [UI] `fleet-panel.tsx`.

## 14. Edge agent & adapters

- Agent dùng chung (`backend/internal/edge/agent`): công bố danh tính + capability (`Announce`), nhận lệnh/setpoint/lease qua NATS, kiểm tra bằng Guard, phát trạng thái, health, sự kiện, ACK (`ACCEPTED`/`APPLIED`/`REJECTED`/`FAILED`), hủy lệnh bất đồng bộ — `agent.go`.
- Adapter `sim` — mô phỏng UGV/USV/UAV/Quadruped với profile giới hạn, chế độ, camera, loại item mission, pin tiêu hao — `backend/internal/edge/adapters/simulator/`.
- Adapter `mavlink` — PX4: telemetry (vị trí, pin, chế độ PX4, RC), heartbeat companion (`auto|on|off`), mission, tham số tinh chỉnh, log, camera khai báo; chế độ điều khiển `off` (chỉ telemetry, mặc định), `mission`, `mission-v2-velocity`, `manual-v2` — `backend/internal/edge/adapters/mavlink/`. Điểm cuối `udp://:14540` mặc định (`ORGCS_EDGE_MAVLINK_ENDPOINT`), system id tùy chọn (`ORGCS_EDGE_MAVLINK_SYSID`).
- Adapter `ros2` — [Một phần] **chưa triển khai** (Stage 8, stub; kiến trúc cầu nối rclpy + socket UDS được mô tả trong file) — `backend/internal/edge/adapters/ros2/ros2.go`.
- Quadruped — có trong enum `VehicleType`, profile simulator và luật validate mission; adapter `mavlink` từ chối khởi động với `--vehicle quadruped` — [Một phần] `cmd/orgcs-edge/main.go`, test `quadruped_test.go`.
- `fake-px4` — giả lập PX4 qua MAVLink (telemetry, RC_CHANNELS, giao thức mission, DO_SET_MODE/MISSION_START) để thử adapter; không phải mô phỏng vật lý — `backend/cmd/fake-px4/main.go`.
- Ghi chú firmware: nguồn mô-đun nhập thủ công v2 — `firmware/manual_v2` (kiểm thử ngoài thiết bị; chưa tích hợp vào firmware đầy đủ theo tài liệu).

## 15. Hạ tầng & triển khai

- Docker Compose (`deploy/compose/docker-compose.yml`): `nats` (2.10), `postgres` (PostGIS 16), `keycloak` 26, `livekit`, `seaweedfs` (object storage), `mailpit` (email dev), `tiles` (Martin), các dịch vụ `fleet`/`telemetry`/`mission`/`control`/`media`/`audit`, `gateway` (Caddy 2.8), `edge-sim` (đội mô phỏng); profile `app`, `sim`, `map`, `obs`.
- Gateway Caddy — định tuyến `/orgcs.api.v1.*` tới từng dịch vụ, `/tiles/*`, `/map/*` (style có template), `/healthz` — `deploy/caddy/Caddyfile`, `Caddyfile.prod`, `routes.caddy`.
- NATS có TLS (CA riêng), người dùng theo dịch vụ/theo robot với quyền subject tối thiểu, auth callout cho robot ghi danh — `deploy/nats/`, `scripts/gen-nats-robots.sh`, `scripts/gen-certs.sh`.
- Keycloak realm cho GCS (`orgcs-web`), Postgres/PostGIS có migration theo từng dịch vụ (`backend/internal/services/*/migrations`), SeaweedFS lưu log xe — `deploy/keycloak`, `deploy/postgres`, `deploy/seaweedfs`.
- LiveKit tự lưu trữ cho video — `deploy/livekit`, ADR-005.
- Quan sát: Prometheus, Grafana, Loki, Tempo, Alloy, nats-exporter, postgres-exporter; dashboards và luật cảnh báo — `deploy/observability/`, `make obs`, `make db-monitor-role`.
- Hồ sơ production (HTTPS, Keycloak production, NATS chỉ TLS) — `deploy/compose/docker-compose.prod.yml`, `make prod-up/prod-down/prod-ps`, `scripts/gen-secrets.sh --production`.
- Dịch vụ systemd cho edge và cầu LiDAR — `deploy/edge/orgcs-edge.service`, `orgcs-lidar-bridge.service`.
- Hồ sơ robot mẫu và đội mô phỏng — `deploy/robots/` (px4-sitl, ugv-201), `deploy/seed/sim-fleet.json`, `robots.json`.
- Quan sát tích hợp trong dịch vụ: log, metrics, tracing — `backend/internal/platform/{logging,metrics,tracing}`.
- Runbook — `docs/runbooks/` (ENROLL_ROBOT, ADD_UGV, CAMERAS, MAPS, OBJECT_STORAGE, OBSERVABILITY, OPERATIONS, PRODUCTION, FIRST_PX4_UGV, UGV_VELOCITY_MV2, UGV_MANUAL_AUTHORITY_CANDIDATE...).

## 16. Công cụ dòng lệnh & Makefile

- `orgcs <all | version | fleet | users | telemetry | mission | control | media | audit>` — chạy backend gộp hoặc từng dịch vụ — `backend/cmd/orgcs/main.go`.
- `orgcs hash-password` — băm bcrypt mật khẩu từ stdin cho `auth.conf` của NATS — `backend/cmd/orgcs/main.go`.
- `orgcs-edge sim` — chạy đội robot mô phỏng từ file fleet (`ORGCS_SIM_FLEET_FILE`) — `backend/cmd/orgcs-edge/main.go`.
- `orgcs-edge run` — chạy một robot với `--adapter sim|mavlink|ros2` (ros2 chưa có), `--vehicle ugv|usv|uav|quadruped` (mavlink từ chối quadruped), xác thực NATS bằng user/pass, creds hoặc nkey, CA TLS, camera, LiDAR, CA gate — `main.go`.
- `orgcs-edge probe` — ghi lại liên kết PX4 qua adapter mavlink thật ra thư mục để phân tích tại hiện trường (`--duration`, `--period`, `--out`) — `backend/cmd/orgcs-edge/probe.go`, `scripts/field-probe.sh`.
- `orgcs-edge keygen` — tạo seed nkey (mode 0600, không ghi đè) và in public key; có chế độ seed account cho auth callout — `keygen.go`.
- `orgcs-edge enroll` — đổi mã ghi danh 10 phút lấy cấu hình và nkey cho robot — `enroll.go`.
- `orgcs-edge version`, `orgcs-camera`, `fake-px4` — xem các mục trên.
- Script — `scripts/enroll-robot.sh` (ghi danh đầu-cuối), `revoke-robot.sh` (quarantine + gỡ NATS user), `gen-secrets.sh`, `gen-certs.sh`, `gen-nats-robots.sh`, `fetch-tiles.sh`, `smoke.sh` (kiểm tra khói qua gateway với token Keycloak), `test-db.sh`, `ugv-parity-check.sh` (so sánh UGV chỉ đọc), `field-probe.sh`.
- Makefile — `proto`, `proto-lint`, `proto-breaking`, `proto-ts`; `build`, `test`, `test-race`, `test-integration`, `lint`, `fmt`, `cover`; `infra`, `run-backend`, `run-backend-devauth`, `run-sim`; `up`, `down`, `logs`, `ps`, `images`, `smoke`; `obs`, `db-monitor-role`; `stress`, `stress-cleanup`; `prod-up/down/ps`; `tiles`; `certs`, `certs-renew`; `nats-users`.

---

## 17. Giới hạn / chưa có

- Adapter `ros2` chưa được triển khai (mã chỉ là stub, ghi "NOT YET IMPLEMENTED"); adapter `mavlink` từ chối quadruped.
- Chế độ AI chỉ là lựa chọn chế độ vận hành; không có bộ thực thi AI trong mã (`docs/MANUAL_AUTHORITY.md`: "selecting it does not implement an AI executor").
- `GetRobot` chưa được frontend gọi trực tiếp (chỉ backend).
- Cấu hình robot (`SaveRobotConfiguration`) được đẩy xuống Edge và bù khi robot kết nối lại; trạng thái đã áp dụng (revision, ghi chú theo trường) chỉ giữ trong bộ nhớ fleet, được dựng lại từ announce sau khi khởi động lại; Edge chỉ kẹp (clamp) giá trị, không nới giới hạn của chính nó. Triển khai cần khởi động lại NATS (auth.conf) và cập nhật cả backend lẫn orgcs-edge.
- Điều khiển bằng tay cầm/bàn phím và manual-v2 phụ thuộc robot khai báo capability vận tốc và (với manual-v2) firmware phát bằng chứng RC; không có trong cấu hình mặc định (`ORGCS_EDGE_MAVLINK_CONTROL=off`).
- Giao diện có tiếng Anh, tiếng Hàn và tiếng Việt. Đơn vị đo chỉ có metric.
- Bản đồ cục bộ SLAM và hiển thị pose khi không có GPS chưa có trên web.
- Đa số tài liệu an toàn nêu các thay đổi (guard RC, manual-v2, firmware) chưa được flash/nghiệm thu thực địa; mã nguồn có nhưng không đồng nghĩa đã được chứng nhận.
