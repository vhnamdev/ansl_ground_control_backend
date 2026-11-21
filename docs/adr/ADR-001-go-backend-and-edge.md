# ADR-001: Go cho core services và edge agent

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Plan P01 yêu cầu backend Go-first. Edge cần một binary tĩnh chạy được trên NUC, Jetson hoặc Raspberry Pi.

## Quyết định

Viết toàn bộ service và `orgcs-edge` bằng Go 1.26. Build tĩnh `CGO_ENABLED=0`. Các service là module trong cùng một Go module, cùng hai binary (`orgcs`, `orgcs-edge`).

## Hệ quả

Một ngôn ngữ cho server và edge, dùng chung package `urp` (validation, checksum) nên server và robot luôn tính checksum giống nhau. ROS 2 không được nhúng vào Go (xem ADR-006).

## Ghi chú

Có thể tách thành nhiều Go module khi có team riêng cho từng service.
