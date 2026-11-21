# ADR-012: Profile triển khai, TURN và VPN

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Có cả lab LAN-only lẫn truy cập Internet (plan §5.3, §12.3).

## Quyết định

`dev`: compose, HTTP, dev auth tuỳ chọn. `lab`: compose trên server LAN, `LIVEKIT_NODE_IP` là IP LAN, robot ở mạng riêng. `internet`: Caddy với domain (ACME), NATS TLS, robot chủ động kết nối ra ngoài qua WireGuard, không mở port inbound tại robot, TURN cho WebRTC. K3s chỉ khi đo được nhu cầu.

## Hệ quả

Profile internet và TLS chưa có file cấu hình riêng (Stage 14).
