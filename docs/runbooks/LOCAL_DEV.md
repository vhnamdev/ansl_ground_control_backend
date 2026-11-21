# Phát triển local

## Công cụ

| Công cụ | Dùng cho | Cài |
|---|---|---|
| Docker + Compose v2 | Hạ tầng và full stack | Bắt buộc |
| Go ≥ 1.26 | Build và test backend | https://go.dev/dl (cài vào `~/.local/go` không cần sudo cũng được) |
| buf, protoc-gen-go, protoc-gen-connect-go | Chỉ cần khi sửa `.proto` | `go install github.com/bufbuild/buf/cmd/buf@v1.50.0 google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6 connectrpc.com/connect/cmd/protoc-gen-connect-go@v1.18.1` |

## Ba cách chạy

**A. Mọi thứ trong Docker** (giống production nhất)

```bash
cp .env.example .env
make up && make smoke
make logs            # theo dõi log
make down            # dừng, vẫn giữ dữ liệu
```

**B. Backend chạy trên host, hạ tầng trong Docker** (vòng sửa code nhanh nhất)

```bash
make infra
make run-backend-devauth          # :8080, token "dev:<user>"
make run-sim                      # terminal 2
```

Muốn dùng Keycloak thật thì chạy `make run-backend`.

**C. Một service riêng lẻ**

```bash
cd backend && go run ./cmd/orgcs telemetry      # đọc ORGCS_* từ môi trường
```

## Robot giả lập

`deploy/seed/sim-fleet.json` định nghĩa 5 robot quanh hồ Hoàn Kiếm:

| Robot | Loại | Đặc điểm |
|---|---|---|
| `ugv-001` | UGV | Bình thường |
| `ugv-002` | UGV | Pin 28 %, mất GPS 8 s mỗi 60 s (để test alert) |
| `usv-001` | USV | Có dòng chảy |
| `uav-001` | UAV | — |
| `ugv-101` | UGV | Nhóm lab-b, rơi 5 % gói tin, trễ 150 ms (để test cách ly và mạng xấu) |

Các trường fault injection: `gps_dropout_every`, `gps_dropout_duration`, `drop_percent`, `latency`, `current_east_mps`, `current_north_mps`, `battery_percent`.

Sạc giả lập: `charge_rate_pps` (%/giây) và `charge_limit_percent` (mức trần, mặc định 100). Robot chỉ sạc khi đã disarm và đứng yên (UAV thì phải đã hạ cánh). Nhờ vậy stack chạy lâu ngày không bị cạn pin về 0 %. Seed mặc định sạc 0,05 %/s (0 → 100 % trong khoảng 33 phút). `ugv-002` bị giới hạn ở 30 % để luôn có một robot pin yếu cho test.

## Kịch bản nhanh bằng curl (dev auth)

```bash
api(){ curl -s -X POST "localhost:8080/orgcs.api.v1.$1" -H "Authorization: Bearer dev:$2" -H 'Content-Type: application/json' -d "${3:-{\}}"; echo; }
LEASE=$(api ControlService/AcquireLease operator '{"robotId":"ugv-001"}' | jq -r .lease.leaseId)
api ControlService/IssueCommand operator "{\"robotId\":\"ugv-001\",\"leaseId\":\"$LEASE\",\"confirmed\":true,\"arm\":{}}"
api ControlService/IssueCommand operator "{\"robotId\":\"ugv-001\",\"leaseId\":\"$LEASE\",\"confirmed\":true,\"setMode\":{\"mode\":\"MANUAL\"}}"
for i in $(seq 30); do api ControlService/SendSetpoint operator "{\"robotId\":\"ugv-001\",\"leaseId\":\"$LEASE\",\"setpoint\":{\"frame\":\"FRAME_BODY_FLU\",\"linearMps\":{\"x\":1.5},\"angularRadps\":{\"z\":0.3}}}" >/dev/null; sleep 0.1; done
api TelemetryService/GetLatestStates viewer '{"robotIds":["ugv-001"]}'   # sau khoảng 0.5 s: mode HOLD, watchdogTripped
```

## Thêm service hoặc RPC

1. Sửa `proto/orgcs/api/v1/*.proto`, chạy `make proto` (Go) và `make proto-ts` (TS).
2. Implement handler trong `backend/internal/services/<svc>/handler.go`. Dòng đầu tiên luôn là `auth.Require(ctx, perm)`. Với robot, dùng `fleetview.Authorize`.
3. Ghi audit cho mọi hành động thay đổi trạng thái (`auditlog.Entry`).
4. Viết unit test cho logic thuần và thêm kịch bản vào `test/integration` nếu có liên quan đến an toàn.
5. Cập nhật `docs/API.md`.

## Reset dữ liệu

```bash
docker compose -f deploy/compose/docker-compose.yml --env-file .env --profile app --profile sim down -v
```
