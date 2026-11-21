# ADR-011: Ranh giới mở rộng (adapter và plugin)

- **Trạng thái:** Chấp nhận
- **Ngày:** 2026-11-13

## Bối cảnh

Thêm robot hoặc cảm biến mà không sửa lõi (plan §1.3, Stage 13).

## Quyết định

Điểm mở rộng hiện có: `edge/adapter.Adapter` (Go interface) và capability-driven UI. Plugin SDK và frontend extension registry để Stage 13.

## Hệ quả

Robot mới chỉ cần một adapter cùng một bản ghi registry.
