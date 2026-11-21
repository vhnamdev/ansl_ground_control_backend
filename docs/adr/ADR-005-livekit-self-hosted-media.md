# ADR-005: LiveKit self-host cho media plane

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Cần WebRTC SFU nhiều viewer, không dùng cloud trả phí (plan P02).

## Quyết định

LiveKit server OSS (`deploy/livekit`), mỗi camera là một room `cam-<robot>-<camera>`. Media service cấp JWT HS256 (tự ký, không kéo SDK) với grant tối thiểu: viewer chỉ subscribe (TTL 10 phút), robot chỉ publish (lấy qua NATS, robot được xác định bằng subject). Edge chạy publisher bên ngoài (GStreamer hoặc `lk`) và truyền `$LIVEKIT_TOKEN`.

## Hệ quả

Video không qua backend. Token không cấp quá 1 camera. Camera giả lập dev dùng `lk --publish-demo`.

## Ghi chú

TURN/coturn cho Internet: ADR-012.
