# ADR-007: Lease, hạn lệnh và an toàn local

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Teleop qua mạng không đảm bảo realtime (plan §9.3, §11.3).

## Quyết định

Lease độc quyền (PK theo robot, upsert atomic), TTL ≤ 60 s, renew mỗi ttl/3, phát lại cho edge mỗi 2 s. Lệnh có `expires_at`, `ttl_ms`, sequence tăng atomic trong DB. Edge Guard kiểm tra lại mọi thứ, dùng đồng hồ monotonic, tolerance skew 2 s. Watchdog 50 Hz gọi `Hold()`. STOP được miễn lease. Chi tiết: SAFETY_BOUNDARY.md.

## Hệ quả

Edge vẫn an toàn kể cả khi backend bị chiếm. Đổi lại, robot lệch đồng hồ > 2 s sẽ từ chối mọi lệnh (fail-safe), nên cần NTP.
