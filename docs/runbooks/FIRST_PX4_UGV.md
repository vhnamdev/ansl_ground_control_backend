# Runbook: lần đầu nối UGV PX4 (chỉ đọc telemetry)

Mục tiêu: xe hiện lên GCS với vị trí, hướng, mode, trạng thái arm, pin. **Không điều khiển xe từ GCS.** Adapter `mavlink` hiện chỉ đọc và từ chối mọi lệnh, kể cả STOP. Xem [HAZARD_ANALYSIS](../safety/HAZARD_ANALYSIS.md).

Cấu hình mặc định: Pixhawk cắm USB vào chính máy đang chạy stack GCS. Robot ID là `ugv-201`, đã được enroll sẵn.

## 0. An toàn (bắt buộc, trước khi cấp nguồn)

- [ ] Safety pilot cầm RC, đã thử kill switch.
- [ ] Buổi đầu: **kê bánh lên** hoặc tháo động cơ. Xe disarm.
- [ ] Mọi người biết: **STOP trên web không dừng xe** ở giai đoạn này.
- [ ] Cáp USB đi gọn, không vướng bánh.

## 1. Chuẩn bị máy GCS (một lần)

```bash
sudo usermod -aG dialout $USER     # quyền mở /dev/ttyACM0; sau đó ĐĂNG XUẤT rồi đăng nhập lại
groups | grep dialout              # kiểm tra
make up                            # stack đang chạy (nếu chưa)
make build                         # tạo backend/bin/orgcs-edge
```

Muốn đổi ID hoặc tên xe thì enroll lại. Lệnh này cũng xoay vòng mật khẩu:

```bash
scripts/enroll-robot.sh ugv-201 --vehicle ugv --name "UGV 201 (PX4)" --model px4-rover --mavlink serial:///dev/ttyACM0
```

## 2. Cắm Pixhawk

```bash
ls -l /dev/serial/by-id/          # thấy ...PX4... hoặc ...Pixhawk... -> ../../ttyACM0
```

- **Đóng QGroundControl** nếu nó đang giữ cổng. Một cổng serial chỉ một chương trình mở được (xem §7 nếu cần chạy cả hai).
- Qua telemetry radio (SiK): cổng là `/dev/ttyUSB0` với baud 57600. Sửa `ORGCS_EDGE_MAVLINK_ENDPOINT='serial:///dev/ttyUSB0:57600'` trong file env.

## 3. Chạy edge agent

```bash
set -a; source deploy/robots/ugv-201.env; set +a
backend/bin/orgcs-edge run
```

Log mong đợi trong vòng vài giây:

```
listening to autopilot (telemetry only)  endpoint=serial:///dev/ttyACM0
mavlink channel open
autopilot found  system_id=1 type=MAV_TYPE_GROUND_ROVER autopilot=MAV_AUTOPILOT_PX4
```

## 4. Kiểm tra trên GCS

Trên frontend: robot `UGV 201 (PX4)` online, **không** có nhãn SIM. Hoặc kiểm tra bằng API:

```bash
T=$(curl -fsS localhost:8180/realms/orgcs/protocol/openid-connect/token -d grant_type=password \
  -d client_id=orgcs-web -d username=viewer -d password=dev-password | python3 -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
curl -s -X POST localhost:8080/orgcs.api.v1.TelemetryService/GetLatestStates -H "Authorization: Bearer $T" \
  -H 'Content-Type: application/json' -d '{"robotIds":["ugv-201"]}' | python3 -m json.tool | head -60
```

| Trường | Mong đợi |
|---|---|
| `freshness` | `FRESHNESS_FRESH` |
| `mode.mode` | Đúng mode trên RC/QGC: `MANUAL`, `HOLD` (=AUTO.LOITER), `AUTO` (=AUTO.MISSION), `RTL`, `POSCTL`… |
| `positionValid` | `true` khi ở ngoài trời và có fix 3D. Trong nhà thì `false`, như vậy là **đúng** |
| `battery.percent` | Khớp QGC. Không có trường này nghĩa là PX4 chưa cấu hình battery monitor |

## 5. Các phép thử (ghi kết quả vào HAZARD_ANALYSIS §6)

| # | Thao tác | Mong đợi |
|---|---|---|
| T1 | Đổi mode bằng RC | `mode` đổi trong ≤ 1 s, có event `mode.changed` |
| T2 | Arm bằng RC (bánh đã kê), rồi disarm | `armed` true/false. Event `armed`, `disarmed`. `control.source` = `LOCAL` khi arm ở MANUAL |
| T3 | Rút USB | Trong ≤ 3 s: event `autopilot.link_lost`, robot chuyển `STALE`, health của adapter `healthy=false` |
| T4 | Cắm lại USB | Agent tự mở lại cổng, có `autopilot.link_restored`, quay về `FRESH` |
| T5 | Bấm STOP trên web | `REJECTED`, lý do "telemetry-only". Xe **không** nhận gì |
| T6 | Thử lấy lease | Bị từ chối: `robot declares no control capabilities` |

Nếu T3/T4 không tự kết nối lại sau khi cắm lại USB (cổng đổi tên thành `ttyACM1`), dùng đường dẫn cố định `serial:///dev/serial/by-id/<tên>` trong file env.

## 6. Đối chiếu hướng và vị trí (ngoài trời, có GPS)

| # | Thao tác | Mong đợi |
|---|---|---|
| T7 | Quay mũi xe về hướng Bắc (la bàn điện thoại) | `headingDeg` ≈ 0 (± vài độ). Mũi tên trên bản đồ GCS chỉ lên |
| T8 | Quay về hướng Đông | ≈ 90 |
| T9 | Đẩy xe đi tới vài mét (disarm) | Vị trí trên GCS di chuyển đúng hướng; `linearVelocityBodyMps.x` > 0, `y` ≈ 0 |
| T10 | So sánh với QGroundControl (§7) | Lat/lon trùng tới khoảng 1e-6, heading trùng |

Sai hướng 90° hoặc 180° nghĩa là có lỗi frame (hazard H5). Dừng lại, lưu log và báo lại.

**Khi robot không tới được GCS** (ngoài trời, khác mạng): chạy trên máy tính của xe

```bash
~/orgcs/field-probe.sh        # copy từ scripts/field-probe.sh
```

Script tạm dừng service `orgcs-edge` (hỏi mật khẩu sudo), chạy chính adapter `mavlink` ở chế độ chỉ đọc qua `orgcs-edge probe`, in trạng thái mỗi giây và cho ghi mốc (`t7 bac`, `t8 dong`, `t9 bat dau`…). Gõ `q` để kết thúc: service chạy lại và mọi thứ được đóng gói thành `~/orgcs/field-<giờ>.tar.gz` (`raw.jsonl` là MAVLink gốc của PX4, `state.jsonl` là RobotState sau chuyển đổi, `events.jsonl`, `marks.tsv`). Gửi file đó để đối chiếu.

## 7. Dùng song song với QGroundControl

Cài [mavlink-router](https://github.com/mavlink-router/mavlink-router), cho nó giữ cổng serial và chia ra UDP:

```bash
mavlink-routerd -e 127.0.0.1:14550 -e 127.0.0.1:14551 /dev/ttyACM0:57600
# edge:  ORGCS_EDGE_MAVLINK_ENDPOINT='udp://:14550'
# QGC:   thêm UDP link cổng 14551
```

## 8. Edge chạy trên máy tính trên xe (Jetson, RPi…)

```bash
cd backend && GOOS=linux GOARCH=arm64 go build -o bin/orgcs-edge-arm64 ./cmd/orgcs-edge
scripts/enroll-robot.sh ugv-201 --vehicle ugv --nats-url nats://<IP-LAN-của-GCS>:4222 --mavlink serial:///dev/ttyACM0
scp backend/bin/orgcs-edge-arm64 deploy/robots/ugv-201.env <robot>:   # rồi chmod 600 file env trên robot
```

Máy GCS phải mở cổng 4222/tcp cho mạng LAN. Robot chủ động kết nối ra, không cần mở cổng trên robot.

Cài thành service để tự chạy khi robot khởi động ([`deploy/edge/orgcs-edge.service`](../../deploy/edge/orgcs-edge.service), sửa `User=` nếu login khác `ansl`). Máy x86_64 (NUC) dùng thẳng `backend/bin/orgcs-edge`:

```bash
# gói cấu hình từ enroll-robot.sh: <id>.env, <id>.nk, nats-ca.pem (script in sẵn lệnh install)
scp backend/bin/orgcs-edge deploy/robots/ugv-201.env deploy/edge/orgcs-edge.service <robot>:
ssh <robot>
sudo install -m 755 orgcs-edge /usr/local/bin/orgcs-edge
sudo install -d -m 750 -o root -g $USER /etc/orgcs
sudo install -m 640 -o root -g $USER ugv-201.env /etc/orgcs/edge.env && rm ugv-201.env
sudo install -m 644 orgcs-edge.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now orgcs-edge
journalctl -u orgcs-edge -f
```

Service chạy với `Nice=10` và CPU/IO weight thấp, hệ thống chỉ đọc, không ghi đĩa, để không tranh tài nguyên với stack điều khiển của robot. Đổi cổng hoặc cấu hình: sửa `/etc/orgcs/edge.env` rồi `sudo systemctl restart orgcs-edge`. Cập nhật binary: `install` lại rồi restart.

UGV 201 (NUC, 2026-11-15): radio SiK trên TELEM1 của Pixhawk 6X, cắm vào NUC: `serial:///dev/serial/by-id/usb-FTDI_FT231X_USB_UART_D30EZFQW-if00-port0:57600`. Từ 2026-11-20 xe dùng nkey + TLS: `/etc/orgcs/{edge.env, ugv-201.nk, nats-ca.pem}`, `ORGCS_NATS_URL='tls://192.168.0.15:4222,tls://100.106.142.100:4222'`. Không dùng cổng FTDI FT232R (`/dev/ttyUSB0`): đó là đường UART riêng của stack CA/docking.

**Từ 2026-11-20, xe nối Pixhawk với NUC bằng USB** (không dùng radio): `ORGCS_EDGE_MAVLINK_ENDPOINT='serial:///dev/serial/by-id/usb-Auterion_PX4_FMU_v6X.x_0-if00'`. PX4 chỉ bật MAVLink trên USB sau khi nhận được MAVLink. Vì vậy với cổng này, adapter gửi HEARTBEAT 1 Hz khai là máy tính trên xe. Đó là frame duy nhất nó gửi, không phải heartbeat GCS (xem HAZARD_ANALYSIS H3). `ORGCS_EDGE_MAVLINK_HEARTBEAT=auto|on|off`: `auto` (mặc định) chỉ bật trên cổng USB của autopilot. Khi Mission V2 bridge cần dùng chung cổng USB, chuyển sang `mavlink-router` (§7).

## 9. Xử lý sự cố

| Triệu chứng | Nguyên nhân / xử lý |
|---|---|
| `permission denied /dev/ttyACM0` | Chưa vào nhóm `dialout` hoặc chưa đăng nhập lại (§1) |
| `fatal: --adapter ... is required` | Chưa `source` file env trong shell hiện tại |
| Không thấy `autopilot found` | Sai cổng, QGC đang giữ cổng, hoặc sai baud với radio. Với USB, PX4 phải bật MAVLink trên USB (mặc định là bật) |
| `nats: authorization violation` | Mật khẩu trong file env cũ (đã enroll lại hoặc đã revoke). Chạy lại `enroll-robot.sh` |
| Event `autopilot.vehicle_mismatch` | Airframe trên PX4 không phải rover. Kiểm tra `SYS_AUTOSTART` |
| Event `autopilot.unexpected` | Không phải PX4 (ví dụ ArduPilot): tên mode sẽ sai, cần adapter riêng |
| Robot hiện lên nhưng không có vị trí | Ở trong nhà, hoặc GPS chưa có fix 3D. Đây là hành vi đúng |

## 10. Kết thúc

`Ctrl-C` agent: robot chuyển STALE rồi OFFLINE. Ghi kết quả T1–T10 vào [HAZARD_ANALYSIS §6](../safety/HAZARD_ANALYSIS.md#6-nhật-ký-thử-nghiệm). Thu hồi khi cần:

```bash
scripts/revoke-robot.sh ugv-201 "lý do"
```

## 11. Mission mode (8b)

**Mặc định là `off`** (chỉ đọc telemetry). Chỉ bật khi đã đọc HAZARD_ANALYSIS §4.1 và người vận hành đang ở cạnh xe, cầm RC, theo checklist §5.1.

Bật trên NUC (file `/etc/orgcs/edge.env`):

```bash
ORGCS_EDGE_MAVLINK_CONTROL='mission'
# Luật công tắc RC = MANUAL. Đo trên xe trước (HAZARD_ANALYSIS §5.1)
ORGCS_EDGE_RC_MANUAL='ch5<1300&&ch8>1700'
```

```bash
sudo systemctl restart orgcs-edge
journalctl -u orgcs-edge -n 20   # phải thấy: "PX4 CONTROL ENABLED ... mavlink_control=mission"
```

Trên GCS: robot có thêm nút Mission / Idle trên mode bar. Luồng: lấy lease → chọn **Mission** → lập kế hoạch → Upload → Start.

**Tắt (rollback)**: đặt `ORGCS_EDGE_MAVLINK_CONTROL='off'` (hoặc xoá dòng) rồi `sudo systemctl restart orgcs-edge`. Mission đã nạp vẫn nằm trên PX4 nhưng GCS không gửi lệnh nào nữa. Muốn xoá hẳn thì dùng QGroundControl.

Khi đang chạy, cách dừng chắc chắn nhất luôn là **RC** (gạt về manual hoặc kill switch). Nút STOP/Pause trên web chỉ chuyển PX4 sang LOITER khi PX4 đang ở AUTO và RC không ở manual.
