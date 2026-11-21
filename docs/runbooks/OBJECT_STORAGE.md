# Object storage (SeaweedFS, S3 API)

Kho file tự host cho các tính năng cần lưu file: ghi hình camera, export replay, bản đồ, log thực địa (plan Stage 11). Nó luôn chạy trong compose (`seaweedfs`), cổng S3 `127.0.0.1:8333`.

| Biến | Ý nghĩa |
|---|---|
| `ORGCS_S3_ENDPOINT` | `seaweedfs:8333` trong Docker, `localhost:8333` khi chạy trên máy |
| `ORGCS_S3_ACCESS_KEY` / `ORGCS_S3_SECRET_KEY` | Credential duy nhất (`orgcs-backend`). Entrypoint sinh file identity từ biến môi trường mỗi lần khởi động |
| `ORGCS_S3_BUCKET` | Bucket mặc định, tạo tự động lúc service khởi động (mặc định `orgcs`) |
| `ORGCS_S3_PUBLIC_ENDPOINT` | Nếu browser tải file qua một địa chỉ khác, presigned URL được ký cho địa chỉ đó |

Code: `backend/internal/platform/objstore`. Có các hàm Put, Get, List, Delete, PresignGet và kiểm tra key, chặn `..`, `/` ở đầu và ký tự điều khiển. Service lấy store qua `app.Deps.Store` (nil nếu không cấu hình).

Quy tắc:
- Object là **private**. Browser không bao giờ nhận credential S3.
- Service kiểm tra quyền của người gọi rồi trả presigned URL ngắn hạn (tối đa 7 ngày, thường vài phút).
- Key nên có dạng `<loại>/<robot_id>/<ngày>/<tên>`, ví dụ `recordings/ugv-201/2026-11-20/front-1015.mp4`.

**Hiện chưa có service nào ghi file.** Hạ tầng, client và integration test (`TestObjectStore`: put/get/presign/list/delete, chặn truy cập không có chữ ký) đã sẵn sàng cho Stage 11.

Dùng thử bằng AWS CLI:

```bash
set -a; source .env; set +a
AWS_ACCESS_KEY_ID=$ORGCS_S3_ACCESS_KEY AWS_SECRET_ACCESS_KEY=$ORGCS_S3_SECRET_KEY \
  aws --endpoint-url http://localhost:8333 s3 ls s3://orgcs/
```

Backup: volume `orgcs_seaweedfs-data`. Có thể dùng `weed backup` hoặc chép volume khi dừng container.
