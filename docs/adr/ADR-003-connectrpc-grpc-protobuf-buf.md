# ADR-003: ConnectRPC + Protobuf + Buf; không dùng BFF riêng

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Browser cần API có kiểu, hỗ trợ stream, chạy được qua HTTP/1.1 và gọi được bằng curl khi debug.

## Quyết định

Hợp đồng nằm trong `proto/` (buf lint STANDARD + breaking check FILE). Browser API dùng ConnectRPC (JSON hoặc protobuf, server-streaming), server cũng nhận gRPC và gRPC-Web (h2c). Telemetry live dùng **Connect server-streaming thay vì WebSocket tự viết**: cùng auth, cùng type, cùng tooling. Không có service BFF riêng. Caddy định tuyến theo prefix `/orgcs.api.v1.<Service>/` tới service sở hữu. Auth là interceptor dùng chung trong mọi service.

## Hệ quả

Bớt một hop và một codebase. Code Go được commit (`backend/gen`), TS sinh vào `frontend/src/gen`. Bidi-streaming không dùng được trên browser, nên setpoint đi qua unary `SendSetpoint` ở 10–20 Hz.

## Ghi chú

Plan ghi 'WebSocket'. Connect streaming đáp ứng cùng mục tiêu (realtime, reconnect, typed).
