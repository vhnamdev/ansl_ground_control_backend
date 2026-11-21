# ADR-004: NATS Core cho live, JetStream chỉ cho event và audit

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Plan P07, P08: không được replay setpoint cũ. Event và audit lại cần bền vững.

## Quyết định

Telemetry, health, announce, lease, setpoint, command dùng **Core NATS** (at-most-once). Stream `ROBOT_EVENTS` (`robot.*.event`) và `AUDIT` (`audit.>`) giữ 30 ngày, dedup 2 phút theo `Nats-Msg-Id`. Consumer durable, ack explicit, xử lý idempotent. Registry dùng KV `fleet_registry`. Edge tắt reconnect buffer và dùng outbox riêng cho event.

## Hệ quả

Mất mạng thì mất telemetry của khoảng thời gian đó (đúng ý đồ). Event không mất.

## Ghi chú

Không bao giờ thêm subject `control.*` vào một stream JetStream.
