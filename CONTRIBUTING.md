# Đóng góp

## Quy trình

1. Tạo nhánh từ `main`: `feat/<scope>-<mo-ta>`, `fix/...`, `docs/...`.
2. Dùng commit kiểu Conventional Commits: `feat(control): ...`, `fix(telemetry): ...`.
3. Trước khi mở PR, chạy:

   ```bash
   make lint test test-race test-integration
   make proto-lint      # nếu có sửa proto
   ```

4. PR mô tả rõ: vấn đề, cách giải quyết, cách test, ảnh hưởng tới an toàn hoặc bảo mật.

## Quy tắc bắt buộc

- **Hợp đồng là nguồn sự thật.** Mọi thay đổi API hoặc URP đều bắt đầu từ `proto/`. `buf breaking` phải pass, hoặc phải có ADR giải thích.
- **Thay đổi liên quan control hoặc safety** (`services/control`, `edge/agent`, `edge/adapters/*`, `urp/frames.go`) cần:
  - test hồi quy (unit và kịch bản e2e),
  - một reviewer độc lập,
  - cập nhật `docs/SAFETY_BOUNDARY.md` (plan §15.3).
- **Không service nào truy cập schema của service khác.** Muốn dùng chéo dữ liệu thì dùng read-model trên NATS.
- **Mọi handler** gọi `auth.Require` trước. Với tài nguyên robot thì gọi thêm `fleetview.Authorize`.
- **Mọi hành động thay đổi trạng thái** ghi `auditlog.Entry`, kể cả khi bị từ chối.
- **Không commit secrets.** Chỉ commit `.env.example` với giá trị dev.
- **Không sửa tay** `backend/gen/` hay `frontend/src/gen/`.
- Code và comment viết bằng tiếng Anh. Tài liệu viết bằng tiếng Việt hoặc tiếng Anh.

## Definition of Done (plan §14.4)

- [ ] Code chạy được và có hướng dẫn.
- [ ] Unit, integration, e2e liên quan đều pass.
- [ ] API, schema, ADR, docs đã cập nhật.
- [ ] Đã kiểm tra quyền, hạn lệnh và đường lỗi theo mức rủi ro.
- [ ] Có migration nếu đổi schema (migration chỉ được tiến).
