# ADR-009: PostgreSQL/PostGIS và chính sách lưu trữ

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Cần DB quan hệ cho registry, mission, lệnh, audit. Telemetry tần suất cao không được làm phình DB (plan §12.1).

## Quyết định

PostgreSQL 16 + PostGIS. Telemetry chỉ lưu bản **down-sample 1 Hz** vào bảng partition theo ngày, ghi bằng `COPY` theo lô, giữ 30 ngày bằng DROP partition. Route mission lưu dạng `geometry(LineString,4326)`, có index GiST. Audit giữ 365 ngày. Migration nhúng trong binary, mỗi schema có bảng `schema_migrations` riêng và dùng advisory lock.

## Hệ quả

Không lưu raw point cloud hay video vào Postgres. Object storage (SeaweedFS) để Stage 11.
