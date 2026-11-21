# Enroll một robot

Lần đầu nối UGV PX4: xem [FIRST_PX4_UGV.md](FIRST_PX4_UGV.md).

## 1–3. Enroll bằng một lệnh (dev và lab)

```bash
make certs   # một lần: CA riêng + chứng chỉ NATS. Đặt ORGCS_TLS_SANS=IP:<IP-GCS> trong .env trước
# Chạy bằng tài khoản MEMBER sẽ sở hữu robot (admin không đăng ký robot được)
ORGCS_USER=<member> ORGCS_PASSWORD=<mật khẩu> \
scripts/enroll-robot.sh ugv-201 --vehicle ugv --name "UGV 201 (PX4)" --site lab-a \
  --model px4-rover --tags px4 --nats-url tls://<IP-GCS>:4222 --mavlink serial:///dev/ttyACM0
```

Script thực hiện các bước sau:

1. Gọi `FleetService.RegisterRobot` bằng token của member (có audit): **người đăng ký là chủ sở hữu**. Nếu robot đã tồn tại (và bạn là chủ) thì chỉ xoay vòng key. Token lấy từ `ORGCS_TOKEN`, hoặc đăng nhập Keycloak bằng `ORGCS_USER` / `ORGCS_PASSWORD`.
2. Sinh **nkey** (`orgcs-edge keygen`) và gọi `FleetService.SetRobotKey`: server **chỉ lưu public key** (bảng `fleet.robot_keys`).
3. Không sửa cấu hình NATS, không reload: NATS hỏi fleet service qua **auth callout** mỗi khi robot kết nối. Fleet chỉ cho vào khi key đã đăng ký, robot đang bật (không quarantine) và có chủ sở hữu, rồi cấp JWT với quyền chỉ trên `robot.<id>.*`.

Đã có key trên robot (ví dụ chuyển ugv-201 từ cách cũ): `--existing-key U...` đăng ký đúng key đó, xoá dòng của robot trong `deploy/nats/robots.local` và reload NATS. Kết nối cũ bị cắt, robot tự kết nối lại qua callout, không cần sửa file nào trên robot.

`--auth password` (cách cũ, chỉ cho người có quyền trên máy chủ): user NATS tĩnh trong `deploy/nats/robots.local`, server chỉ lưu bcrypt.
4. Ghi gói cấu hình vào `deploy/robots/` (mode 600, gitignored):
   - `<id>.env`: cấu hình edge agent;
   - `<id>.nk`: seed, **bản duy nhất**;
   - `nats-ca.pem`: CA để robot kiểm tra server.

   Script in sẵn lệnh `scp` + `install` vào `/etc/orgcs/`. Chép xong thì xoá `<id>.nk` trên GCS.

`robotId` phải khớp `^[a-z0-9][a-z0-9-]{1,62}$`, không đổi được sau khi tạo, và không được trùng ID của robot giả lập. Fleet **bỏ qua announce từ robot chưa đăng ký** (có audit `fleet.announce` DENIED), từ robot khai sai `vehicle_type`, và từ robot không tương thích URP.

User NATS sinh ra chỉ được publish `robot.<id>.>` (trừ các subject điều khiển) và chỉ subscribe subject điều khiển, mission và inbox của chính nó.

Chạy agent trên robot:

```bash
set -a; source /etc/orgcs/edge.env; set +a; orgcs-edge run
```

Credential chỉ truyền qua biến môi trường hoặc file (`ORGCS_NATS_NKEY_FILE`, `ORGCS_NATS_CA_FILE`), không bao giờ qua flag (để không lộ trong `ps`). URL `tls://` bắt buộc TLS. Nhiều URL cách nhau bằng dấu phẩy (ví dụ LAN và Tailscale). Agent chủ động kết nối ra ngoài, không cần mở port inbound trên robot. `--adapter` là bắt buộc: thiếu cấu hình thì agent dừng, không tự chạy simulator.

**Nếu cần thu hồi mà không reload server**: dùng NATS decentralized auth (operator, account, user JWT + nkey) để cấp và thu hồi không cần đụng file cấu hình server:

```bash
nsc add user --account ROBOTS ugv-003 \
  --allow-pub 'robot.ugv-003.>' --deny-pub 'robot.ugv-003.control.>' --deny-pub 'robot.ugv-003.mission.upload' \
  --allow-pub 'robot.ugv-003.control.ack' \
  --allow-sub 'robot.ugv-003.control.lease,robot.ugv-003.control.setpoint,robot.ugv-003.control.command,robot.ugv-003.mission.upload,_INBOX.ugv-003.>' \
  --allow-pub-response
nsc generate creds --account ROBOTS --name ugv-003 > ugv-003.creds   # chép lên robot, chmod 600
# agent: --nats-creds /etc/orgcs/ugv-003.creds
```

> Adapter `mavlink` (PX4) hiện **chỉ đọc**: telemetry có, mọi lệnh đều bị từ chối. Adapter `ros2` vẫn là skeleton.

## 4. Kiểm tra

- `FleetService.GetRobot`: `connectivity = ONLINE`, có `identity` và `capabilities`.
- NATS: `curl localhost:8222/connz?auth=1` thấy kết nối tên `orgcs-edge/ugv-003`.

## 5. Quarantine và thu hồi

```bash
scripts/revoke-robot.sh ugv-201 "lý do"
```

1. `FleetService.SetRobotEnabled{enabled:false, reason}`: từ chối lease, lệnh (trừ STOP) và upload. Robot dùng key qua API bị **ngắt kết nối ngay** (system account `$SYS.REQ.SERVER.<id>.KICK`) và callout từ chối khi nó kết nối lại.
2. Thu hồi hẳn key: `FleetService.RevokeRobotKey{robot_id, reason}` (chủ sở hữu hoặc admin): kết nối bị cắt trong vài trăm ms, kết nối lại nhận `authorization violation`. Robot kiểu cũ (robots.local): xoá dòng và reload NATS.
3. Nếu robot đang bị điều khiển, gọi thêm `ControlService.RevokeLease`.

Khi tài khoản chủ sở hữu bị xoá, robot bị quarantine, mất chủ, **key bị xoá** và kết nối bị cắt: ai giữ seed cũng không vào lại được, kể cả sau khi admin chuyển robot cho member khác (member mới đăng ký key mới). JWT cấp cho robot hết hạn sau 1 giờ: nếu lệnh kick lỗi, đó là giới hạn trên (HAZARD_ANALYSIS H7).
