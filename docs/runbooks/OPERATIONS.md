# Vận hành

## Health

| Endpoint | Ý nghĩa |
|---|---|
| `GET /healthz` (mọi service, cổng 8080 trong container) | Process còn sống |
| `GET /readyz` | DB + NATS OK. Trả 503 kèm chi tiết từng dependency |
| `GET /metrics` | Prometheus |
| `http://<nats>:8222/varz`, `/connz`, `/jsz` | NATS và JetStream |

Dashboard, log, trace và alert rules: [OBSERVABILITY.md](OBSERVABILITY.md). Production: [PRODUCTION.md](PRODUCTION.md).

## Metric nên đặt alert

| Metric | Điều kiện | Ý nghĩa |
|---|---|---|
| `orgcs_fleet_robots{connectivity="CONNECTIVITY_OFFLINE"}` | tăng | Robot mất kết nối |
| `rate(orgcs_nats_messages_total{result="rejected"}[5m])` | > 0 kéo dài | Robot gửi dữ liệu sai (frame lỗi, spoof) |
| `rate(orgcs_nats_messages_total{result="unregistered"}[5m])` | > 0 | Có thiết bị chưa enroll đang kết nối |
| `orgcs_control_commands_total{status="COMMAND_STATUS_EXPIRED"}` | tăng | Link tới robot không trả ACK |
| `histogram_quantile(0.99, rate(orgcs_rpc_duration_seconds_bucket[5m]))` | > 250 ms | API chậm |
| Log `audit publish failed` | có | JetStream lỗi, audit có nguy cơ mất |

## Sự cố thường gặp

| Triệu chứng | Kiểm tra |
|---|---|
| Robot luôn `NEVER_SEEN` | Đã đăng ký chưa? NATS user/mật khẩu đúng chưa (`/connz`)? `vehicle_type` có khớp registry không? Log fleet: `announce from unregistered robot` |
| Mọi lệnh bị `REJECT_REASON_EXPIRED` | Đồng hồ robot lệch > 2 s. Chạy chrony hoặc NTP |
| `NO_LEASE` dù UI đang giữ lease | Edge chưa nhận grant (chờ ≤ 2 s) hoặc lease đã hết hạn vì không renew |
| Video đen | `lk room list` có publisher chưa? `LIVEKIT_NODE_IP` đúng chưa? UDP 7882 có mở không? |
| `unauthenticated: ... issuer` | `ORGCS_OIDC_ISSUER` phải khớp URL mà browser dùng để login (`KC_HOSTNAME`) |
| Telemetry service không ghi lịch sử | Log `history flush failed`. Partition hôm nay đã được tạo chưa (tự tạo mỗi giờ)? |

## Backup và restore

```bash
# Postgres (mọi schema)
docker compose -f deploy/compose/docker-compose.yml --env-file .env exec -T postgres \
  pg_dump -U orgcs -Fc orgcs > orgcs-$(date +%F).dump
# restore
docker compose ... exec -T postgres pg_restore -U orgcs -d orgcs --clean < orgcs-YYYY-MM-DD.dump
# JetStream (stream AUDIT, ROBOT_EVENTS) và KV
nats stream backup AUDIT ./backup/AUDIT   # cần nats CLI
```

Registry KV `fleet_registry` không cần backup: fleet dựng lại từ DB khi khởi động. Keycloak: export realm (`kc.sh export`).

## Nâng cấp

1. `make images VERSION=x.y.z`.
2. Migration tự chạy khi service khởi động. Advisory lock đảm bảo an toàn khi có nhiều replica. Migration chỉ được tiến, không lùi. Muốn rollback DB thì restore backup.
3. Thứ tự rolling: audit, fleet, các service còn lại, gateway. Edge agent có thể nâng cấp độc lập vì URP v1 tương thích ngược theo quy tắc của buf breaking.
