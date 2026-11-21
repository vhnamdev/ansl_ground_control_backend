# Tiến độ theo stage (plan §13)

Cập nhật: 2026-11-21. Ký hiệu: ✅ xong và có bằng chứng · 🟡 một phần · ⬜ chưa làm.

| Stage | Nội dung | Trạng thái | Đã làm | Còn lại |
|---|---|:-:|---|---|
| 0 | Discovery, ADR | 🟡 | ADR-001…012, SAFETY_BOUNDARY, SECURITY, ARCHITECTURE | PRD theo persona, DATA_INVENTORY từ robot thật, SLO đo được |
| 1 | Repo, CI, hạ tầng local | ✅ | Monorepo, compose có profile, Makefile, `.env.example`, CI (lint, test, race, integration, buf, docker, govulncheck) | SBOM và license scan |
| 2 | URP v1 + simulator | ✅ | Proto URP, edge agent, simulator UGV/USV/UAV có seed, fault injection, ACL NATS theo robot, từ chối frame lỗi, kiểm tra tương thích `min/max_protocol` (e2e), sạc pin giả lập | — |
| 3 | Fleet, login, RBAC | ✅ | 3 role admin/member/viewer. **Đội robot riêng**: mỗi robot đúng 1 chủ (member tự đăng ký), chia sẻ VIEW/DRIVE, admin chuyển chủ/xem tất cả nhưng không lái. Trang Users (admin tạo/xoá/đặt lại mật khẩu), "Quên mật khẩu" phải qua admin duyệt rồi mới gửi link đặt mật khẩu mới. Key robot qua **NATS auth callout** (thu hồi = cắt kết nối ngay). Request id chống gửi trùng lệnh/upload | ugv-201 vẫn dùng key tĩnh: chuyển sang callout khi có người tại chỗ |
| 4 | Telemetry realtime | ✅ | Validate, freshness theo đồng hồ server, stream throttle, lịch sử partition và downsample, bản đồ tự host (Martin + PMTiles, ADR-010). Frontend: bản đồ vệ tinh (Esri, đổi được qua env), màu riêng mỗi xe, vệt đường đi, H/G, tuyến mission, thẻ robot trên bản đồ, mode bar | Chart chi tiết |
| 5 | Camera self-host | 🟡 | LiveKit 1.13, token theo camera, 8 camera giả lập publish thật | Frontend player, đo latency, TURN |
| 6 | Mission planner | ✅ backend | Validate (geofence, theo loại xe, capability), version bất biến, PostGIS route, upload với checksum ACK, theo dõi trạng thái chạy, import/export QGC | **Frontend**: editor |
| 7 | Control + safety (sim) | ✅ backend | Lease độc quyền, TTL, sequence, Guard ở edge, watchdog, STOP, audit, e2e cho stale/replay/forged | Frontend dead-man/gamepad, hazard analysis viết thành tài liệu, review độc lập |
| 8 | UGV thật | 🟡 | 3 operating mode: MANUAL (công tắc RC, thắng mọi lệnh), MISSION (chọn trên web), AI (để trống). Mission PX4 native (upload + đọc lại + start/pause/resume/abort) sau cổng `ORGCS_EDGE_MAVLINK_CONTROL=mission`, mặc định **off**, đã chạy đạt với `fake-px4` (HAZARD_ANALYSIS §4.1, checklist §5.1 chờ thử tại chỗ). Adapter PX4 **chỉ đọc** khi off, `fake-px4`, hazard analysis 8a. UGV 201 trên xe thật (radio SiK, agent là systemd service trên NUC, nkey + TLS): T1–T6 đạt (2026-11-15). Công cụ ghi log ngoài trời `orgcs-edge probe` + `field-probe.sh` | T7–T10 ngoài trời (đối chiếu frame), cấu hình battery monitor PX4, sau đó 8b theo cổng trong HAZARD_ANALYSIS §5. **Lệnh voice/text tới coordinator của UGV** (đã có thiết kế, chưa làm) |
| 9 | Sensor 2D/3D, AI | ⬜ | `SensorCapability` trong URP | Stream LiDAR, AI overlay |
| 10 | USV/UAV | 🟡 | Simulator và capability USV/UAV, panel dữ liệu riêng (`UsvState`/`UavState`), luật mission UAV | Adapter thật |
| 11 | Replay & analytics | 🟡 | Lịch sử state, log event, object storage SeaweedFS (S3) + client `objstore` có integration test | Timeline đồng bộ, export, ghi hình video (chưa service nào ghi file) |
| 12 | Multi-robot ops | 🟡 | Lease riêng cho từng robot, fleet stream | Handover, giao mission theo nhóm, load test |
| 13 | Plugin SDK | ⬜ | Interface adapter | Manifest, registry |
| 14 | Production hardening | 🟡 | Rate limit theo IP, user NATS theo service (quyền tối thiểu, có kiểm chứng phủ định), nkey cho robot, NATS TLS với CA riêng, production từ chối secret dev, `gen-secrets.sh`, overlay production (HTTPS tự động, Keycloak prod, đóng cổng nội bộ, đã chạy thử). Prometheus + Grafana + Loki + Tempo + OTel trace, 10 alert rules | TURN, kênh báo alert, backup tự động, SBOM/license scan, chaos test, NATS JWT (nếu cần thu hồi không reload) |

**Milestone:** M0 ✅. M1 có backend ✅, chờ frontend. M2 có backend ✅ trên simulator, chờ UI teleop và review an toàn độc lập.
