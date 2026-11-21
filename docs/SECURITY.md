# Bảo mật

## 1. Danh tính

| Chủ thể | Cơ chế | Mã |
|---|---|---|
| Người dùng | Keycloak OIDC: access token JWT (RS256). Kiểm tra chữ ký qua JWKS, `iss`, `exp`, `azp=orgcs-web` | `internal/platform/auth/verifier.go` |
| Robot | **nkey** riêng cho từng robot (server chỉ giữ public key, bảng `fleet.robot_keys`). NATS hỏi fleet service qua **auth callout**: chỉ robot có chủ, đang bật mới được cấp JWT (hết hạn 1 giờ) với ACL theo `robot_id`. Thu hồi = ngắt kết nối ngay bằng system account. Kết nối TLS | `internal/services/fleet/authcallout.go`, `scripts/enroll-robot.sh` |
| Service | User NATS riêng cho từng service, chỉ được đụng subject cần thiết (`svc-fleet`, `svc-control`…). Mỗi service có role Postgres riêng | `scripts/gen-nats-robots.sh`, `00-init.sh` |
| Camera | JWT LiveKit ngắn hạn, scope theo đúng 1 room/camera, viewer chỉ subscribe, robot chỉ publish | `internal/services/media` |

Chế độ `ORGCS_AUTH_MODE=dev` (token `dev:<user>`) **bị chặn khi `ORGCS_ENV=production`**. Production cũng từ chối khởi động khi còn mật khẩu dev, NATS không TLS hoặc CORS `localhost`/`*` (`config.productionChecks`, có test). Xem [runbooks/PRODUCTION.md](runbooks/PRODUCTION.md).

## 2. Threat model tối thiểu (plan §11.4) và biện pháp

| Mối đe dọa | Biện pháp đã có |
|---|---|
| Token bị đánh cắp | Access token sống 5 phút (realm), refresh qua OIDC, không log token |
| Robot A giả làm robot B | NATS ACL theo subject. Server kiểm tra `header.robot_id == subject` (`urp.CheckHeader`) |
| Robot tự gửi lệnh điều khiển cho chính nó | ACL chặn robot publish lên `control.*` và `mission.upload` của chính nó |
| Một service bị chiếm quyền rồi điều khiển robot | Chỉ `svc-control` publish được `control.*`, chỉ `svc-mission` publish được `mission.upload`, chỉ `svc-fleet` ghi được registry. Đã kiểm chứng: `svc-media` gửi `control.command` bị NATS từ chối |
| Nghe lén, giả mạo trên đường robot ↔ server | NATS TLS 1.3 với CA riêng (`make certs`). Production bắt buộc TLS |
| Lộ credential robot từ server | Server chỉ lưu public nkey (hoặc bcrypt với robot cũ). Seed chỉ nằm trên robot |
| Flood API, cạn kết nối stream | Rate limit theo IP client (token bucket + giới hạn request đồng thời), trả `resource_exhausted`. Chỉ gateway được khai `X-Forwarded-For`. Body tối đa 4 MiB (service), 8 MB (gateway) |
| Wildcard subscribe/publish | `robot_id` bị giới hạn bằng regex. Inbox riêng `_INBOX.<id>.>` cho mỗi robot |
| Command spoofing/replay | Lease + operator + sequence + TTL + kiểm tra skew ở edge (xem SAFETY_BOUNDARY) |
| Race giữa các operator | Upsert lease atomic trong 1 câu SQL. Sequence tăng atomic |
| Leo thang quyền | RBAC trong từng handler (`auth.Require`). Admin không có teleop |
| Lộ thông tin robot giữa các tenant | Robot ngoài nhóm trả `not_found` giống robot không tồn tại. Stream lọc lại theo từng message |
| Payload sensor độc hại | Từ chối NaN/Inf, phạm vi WGS84, `max_payload` 1 MB, robot chưa đăng ký bị bỏ |
| Client chậm làm nghẽn server | Hub ngắt subscriber chậm. NATS `write_deadline` 2 s. Telemetry coalesce |
| Plan file độc hại | Import QGC giới hạn 5 MiB, parse có kiểu, item lạ bị bỏ qua |
| SQL injection | Chỉ dùng query có tham số. Identifier qua `pgx.Identifier.Sanitize` |
| Lộ camera | Mỗi camera một room, token subscribe-only, TTL 10 phút, mở camera được audit |

## 3. Giới hạn đã biết (cần làm trước production)

1. **User NATS `orgcs-svc` quyền `>`** vẫn tồn tại cho chế độ `orgcs all` trên máy dev và integration test. Trong Docker không service nào dùng nó. Các service vẫn có quyền dùng toàn bộ JetStream API (`$JS.API.>`).
2. **Thu hồi robot cần reload NATS** (nkey nằm trong `auth.conf`). Nếu cần thu hồi tức thời mà không reload, chuyển sang NATS decentralized JWT (`nsc`, xem [runbooks/ENROLL_ROBOT.md](runbooks/ENROLL_ROBOT.md)).
3. **TLS**: dev chạy HTTP trên `:8080`. Production có HTTPS tự động (`docker-compose.prod.yml`). Chưa có TURN/TLS cho LiveKit. WireGuard cho robot là tuỳ chọn (ADR-012). Postgres trong mạng Docker không dùng TLS.
4. **Bất biến của audit chỉ ở mức ứng dụng.** Role `audit_svc` là owner nên về lý thuyết có thể UPDATE. Hardening: tách role chỉ có INSERT, hash-chain cho entries.
5. **Camera giả lập** dùng API key LiveKit trong container `edge-sim` (vì `lk` CLI tự tạo token). Robot thật phải dùng `$LIVEKIT_TOKEN` scope theo camera do media service cấp.
6. Rate limit theo IP, chưa theo user. Nhiều người sau cùng một NAT dùng chung một giới hạn (chỉnh bằng `ORGCS_RATE_LIMIT_*`).
7. Chưa có SBOM, quét dependency hay license trong CI (đã có `govulncheck` trong workflow).

## 4. Báo cáo lỗ hổng

Gửi riêng cho người phụ trách dự án. Không mở issue công khai cho lỗ hổng chưa được vá.
