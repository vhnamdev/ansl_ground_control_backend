# ADR-002: Ranh giới service và ownership dữ liệu

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Cần microservice có ownership rõ ràng nhưng tránh distributed monolith (plan §2.1, §6.2).

## Quyết định

6 service: fleet, telemetry, mission, control, media, audit. Mỗi service sở hữu đúng 1 schema Postgres với role riêng (`deploy/postgres/init`). Dữ liệu dùng chéo đi qua read-model trên NATS: KV `fleet_registry` (fleet là writer duy nhất) và stream `AUDIT`/`ROBOT_EVENTS`. Không có RPC đồng bộ giữa các service trên hot path. Mọi module chạy được trong 1 process (`orgcs all`) hoặc tách container.

## Hệ quả

Kiểm tra quyền robot ở mọi service không phụ thuộc vào việc fleet còn sống. Đổi lại, read-model chỉ eventually consistent: thay đổi access group có hiệu lực sau vài ms đến vài giây.

## Ghi chú

Khi một service cần dữ liệu mới của service khác, ưu tiên publish read-model thay vì gọi RPC.
