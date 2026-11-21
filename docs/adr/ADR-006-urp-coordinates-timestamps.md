# ADR-006: Universal Robot Protocol, toạ độ và thời gian

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Cần một hợp đồng chung cho nhiều autopilot và loại xe mà không đổi dấu ngầm (plan §8).

## Quyết định

URP v1 (`proto/orgcs/urp/v1`): WGS84 với altitude reference tường minh. Body velocity theo FLU, attitude theo ENU. Heading tính bằng độ, chiều kim đồng hồ từ Bắc thật. Mọi frame có header (`sequence`, `session_id`, source time, monotonic). Server **không tin đồng hồ robot**: freshness và liveness dùng thời điểm server nhận. Phép biến đổi ENU↔NED, FLU↔FRD nằm trong `urp/frames.go` và có golden test. Checksum mission = SHA-256 của protobuf deterministic gồm items, fence, defaults, vehicle type.

## Hệ quả

Adapter MAVLink phải chuyển đổi tường minh. NaN/Inf luôn bị từ chối.

## Ghi chú

Thay đổi cách mã hoá checksum là breaking change của protocol.
