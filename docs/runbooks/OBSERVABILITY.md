# Giám sát: metric, log, trace, alert

Bật cùng `make up` (profile `obs`), hoặc bật riêng bằng `make obs`. Cấu hình nằm trong `deploy/observability/`.

| Thành phần | Địa chỉ | Việc |
|---|---|---|
| Grafana 12 | `http://localhost:3001` (`admin` / `GRAFANA_ADMIN_PASSWORD`) | Dashboard, Explore, alert |
| Prometheus 3 | `http://localhost:9090` | Metric (giữ 30 ngày), alert rules |
| Loki 3 | nội bộ `loki:3100` | Log mọi container (giữ 14 ngày) |
| Tempo 2 | nội bộ `tempo:4318` (OTLP) | Trace lời gọi API (giữ 72 giờ) |
| Alloy | nội bộ | Đọc log container qua Docker socket (read-only), đẩy vào Loki |
| nats-exporter, postgres-exporter | nội bộ | Metric NATS / JetStream, Postgres |

Grafana và Prometheus chỉ nghe trên `ORGCS_OBS_BIND` (mặc định `127.0.0.1`). Nếu cần xem từ máy khác, dùng `ssh -L 3001:localhost:3001 <gcs>`. Không mở hai cổng này ra Internet.

## Prometheus đọc metric từ đâu

| Job | Target | Metric chính |
|---|---|---|
| `orgcs` | 6 service, `:8080/metrics` | `orgcs_rpc_duration_seconds`, `orgcs_rpc_streams_active`, `orgcs_http_rate_limited_total`, `orgcs_nats_messages_total`, `orgcs_control_commands_total`, `orgcs_control_leases_active`, `orgcs_fleet_robots`, metric runtime của Go |
| `gateway` | Caddy `:9180` | `caddy_http_requests_total`, thời gian xử lý |
| `nats` | exporter | `gnatsd_varz_*` (kết nối, msg/s, slow consumers), JetStream |
| `postgres` | exporter (role `orgcs_monitor`, chỉ có `pg_monitor`) | `pg_up`, `pg_stat_activity_count` |
| `keycloak` | `:9000/metrics` | đăng nhập, JVM |
| `livekit` | `:6789` | phòng, track, packet |

Kiểm tra: `http://localhost:9090/targets`. Mọi target phải ở trạng thái `up`.

## Log

Service backend ghi log dạng JSON (`ORGCS_LOG_JSON=true`). Alloy tách `level` thành label, còn `trace_id` đưa vào structured metadata. Một số truy vấn trong Grafana (Explore, chọn Loki):

```logql
{service="control"}                                  # một service
{service=~"fleet|telemetry", level=~"WARN|ERROR"}    # cảnh báo/lỗi
{service="nats"} |= "Violation"                      # vi phạm quyền NATS (credential sai, robot gửi nhầm subject)
{service=~".+"} | trace_id="<id>"                    # mọi log của một trace
```

## Trace

Mỗi RPC unary là một span (`otelconnect`). Stream dài như WatchFleet hay StreamTelemetry không được trace. Log ghi kèm context trong lúc xử lý sẽ có `trace_id`. Trong Grafana, mở Tempo rồi bấm "Logs for this span" để xem log tương ứng.

| Biến | Mặc định | Ý nghĩa |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://tempo:4318` (compose) | Để trống: tắt tracing hoàn toàn |
| `OTEL_TRACES_SAMPLER` / `_ARG` | `parentbased_traceidratio` / `1.0` | Tỉ lệ lấy mẫu. Production: khoảng `0.1`–`0.2` |

Tempo không chạy thì service vẫn hoạt động bình thường, chỉ mất span.

## Alert

Luật nằm trong `deploy/observability/prometheus/rules/orgcs.yml`. Xem ở `http://localhost:9090/alerts`, hoặc trong Grafana: Alerting, Alert rules.

| Luật | Khi nào |
|---|---|
| `TargetDown` | Một thành phần không đọc được metric trong 1 phút |
| `APIHighErrorRate` | Hơn 5 % RPC lỗi phía server (internal/unknown/unavailable) trong 5 phút |
| `APISlow` | p95 trên 500 ms trong 10 phút |
| `RateLimiterRejecting` | Rate limit chặn hơn 1 req/s trong 5 phút |
| `RobotMessagesRejected` | Robot gửi frame sai, sai phiên bản, hoặc chưa đăng ký |
| `ControlCommandsFailing` | Lệnh bị từ chối, hết hạn hoặc thất bại trong 10 phút qua |
| `NATSSlowConsumers` | NATS cắt client chậm |
| `PostgresDown`, `PostgresConnectionsHigh` | DB chết, hoặc dùng hơn 80 % số kết nối |

**Chưa có kênh báo.** Khi có người trực, thêm contact point trong Grafana (Telegram, email…) hoặc Alertmanager. Sửa luật xong thì nạp lại bằng `curl -X POST localhost:9090/-/reload`.

## Dashboard

Dashboard `ORGCS — Tổng quan` được provision từ `deploy/observability/grafana/dashboards/orgcs-overview.json`. Sửa trên giao diện sẽ không được lưu. Muốn sửa: sửa trên giao diện, Export dạng JSON, ghi đè file đó, rồi khởi động lại Grafana.
