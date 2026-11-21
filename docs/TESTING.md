# Kiểm thử

## Cách chạy

```bash
make test               # unit (không cần hạ tầng)
make test-race          # unit + race detector
make test-integration   # e2e: tự bật NATS + PostGIS bằng compose
make smoke              # stack Docker đang chạy, token Keycloak thật, qua gateway
```

## Các tầng test

| Tầng | Vị trí | Nội dung |
|---|---|---|
| Unit — giao thức | `internal/urp` | Validate state (NaN/Inf lồng nhau, spoof robot_id, phạm vi), golden test ENU↔NED và FLU↔FRD, heading↔yaw, quaternion, SequenceTracker, checksum mission (bỏ qua identity, nhạy với vị trí) |
| Unit — hình học | `internal/geo` | Haversine, destination/bearing round-trip, ENU round-trip, polygon contains, giao đoạn thẳng, tự cắt |
| Unit — an toàn edge | `internal/edge/agent` | **Guard**: no lease, sai lease, sai operator, hết hạn, skew, vượt giới hạn, sai mode, e-stop, robot khác, kind không hỗ trợ, replay/reorder, lệnh bị từ chối không tiêu seq, lease hết hạn theo đồng hồ monotonic, revoke/supersede, grant đến muộn, STOP không cần lease nhưng vẫn kiểm tra hạn. Outbox |
| Unit — simulator | `internal/edge/adapters/simulator` | Hướng chuyển động đúng heading, Hold dừng xe, mission UGV hoàn thành + về home, mission bị sửa (tampered) bị từ chối, UAV takeoff → waypoint → land → tự disarm, không disarm khi đang bay, GPS dropout, mọi state sinh ra đều hợp lệ, e-stop |
| Unit — services | `internal/services/*` | Ma trận validation mission (11 loại lỗi, luật UAV, capability robot), QGC round-trip và item không hỗ trợ, WKT lon/lat. Giới hạn setpoint, lệnh nguy hiểm, ánh xạ ACK. Coalescing/rate-limit/thứ tự freshness/overflow của telemetry, ingest + chuyển FRESH→STALE→OFFLINE. Liveness của fleet. Hysteresis và debounce của alert. Claims token LiveKit |
| Unit — platform | `internal/platform/*` | Ma trận role, robot access fail-closed, parse bearer, dev verifier bất biến, config cấm dev-auth ở production, hub ngắt consumer chậm |
| **Integration (e2e)** | `test/integration` | 6 service + NATS + PostGIS thật + 2 robot giả lập dùng credential NATS riêng, gọi qua Connect client (xem bên dưới) |
| Smoke | `scripts/smoke.sh` | Stack Docker hoàn chỉnh: Caddy, Keycloak OIDC, role DB từng service |

## Bằng chứng exit gate (plan §13)

`TestEndToEnd` kiểm chứng:

| Exit gate | Subtest |
|---|---|
| S2: robot khai báo capability qua messaging có xác thực | `robots come online with capabilities` |
| S2: frame lỗi bị từ chối | unit `TestValidateState` + metric `orgcs_nats_messages_total{result="rejected"}` |
| S3: user nhóm A không xem hoặc điều khiển được robot nhóm B | `robot isolation between groups` |
| S3: ONLINE/STALE/OFFLINE đúng khi heartbeat dừng | unit `TestLivenessTransitions`, `TestIngestAndFreshness` |
| S4: telemetry realtime, không hiển thị sai thời gian | `live telemetry stream` + freshness theo đồng hồ server |
| S5: user ngoài quyền không mở được track | `camera tokens are scoped` (+ thủ công: `lk room list` thấy 8 room có publisher) |
| S6: mission invalid không publish được. ACK khớp checksum. Trạng thái server khác trạng thái robot | `mission lifecycle with checksum ack` |
| S7: mọi lệnh không có lease bị từ chối | `lease is exclusive`, `edge rejects ... forged` |
| S7: không có stale command nào được thực thi | `edge rejects stale, replayed and forged commands` |
| S7: fail-safe local khi mất lệnh | `teleop and watchdog fail-safe`, `lease release revokes control on the edge` |
| Audit đầy đủ, kể cả lệnh bị từ chối | `denials are audited` |

## Chưa có (theo plan §14)

- E2E trên browser (Playwright): làm khi có frontend.
- SITL/HIL cho PX4/ArduPilot/ROS 2: Stage 8.
- Load/soak test (hàng chục đến hàng trăm robot giả lập): `orgcs-edge sim` đã sẵn sàng làm load generator. Cần thêm kịch bản và đo đạc.
- Chaos test (NATS/DB down, lệch đồng hồ): `drop_percent` và `latency` trong `sim-fleet.json` đã có để bắt đầu.
- Đo glass-to-glass latency của video.

## Stress test (`make stress`)

`backend/test/stress` drives a running stack (`make up`) and checks **correctness under load**, not only that it stays up. While the test runs, `make stress` disables the per-IP rate limit (the tool runs from a single IP to simulate many browsers), then turns it back on afterwards. The simulated robots run in their own process, so the load generator cannot starve their heartbeats. `make stress-cleanup` removes the `stress-*` robots.

| Scenario | Checks |
|---|---|
| fleet | N robots (default 300 × 10 Hz) register and come ONLINE |
| streams | 300 WatchTelemetry + 300 WatchFleet: no broken streams, delivery rate, data age |
| api | 128 workers on read RPCs: p99, 0 errors |
| lease | 50 robots × 20 concurrent AcquireLease from 2 operators: exactly one holder each; 20 Hz setpoints; robot A's lease refused on robot B |
| mission | 10 concurrent edits of one revision: exactly one wins. 20 concurrent uploads to one robot: one live upload, robot checksum == server. 5 concurrent MISSION_START: executed once |
| isolation | outsider (lab-b) polls and streams during load: no lab-a robot in any response |
| chaos | restart NATS, telemetry, Postgres in turn: recovery time, no stuck leases |

Results on 2026-11-20 (16-core PC, whole stack + observability on the same host, 300 robots, 3000 state msg/s):

| Measurement | Result |
|---|---|
| Telemetry streams | 7.6 million updates in 45 s, 0 broken, data age p95 137 ms |
| API | ~4900 req/s with 128 workers, 0 errors; p99: ListRobots 266 ms, the rest < 80 ms |
| Setpoints | 50 robots × 20 Hz, p99 1.5 ms |
| Recovery | NATS 1.6 s, telemetry 1.0 s, Postgres 1.5 s, all 300 robots ONLINE again |
| Per-IP rate limit (enabled) | one IP at ~29 000 req/s is throttled; a request from another machine (NUC) still goes through |

Bugs found and fixed by this test:
1. **Concurrent uploads to one robot** deadlocked Postgres (19/20 `internal` after 11 s), and the server's "live" upload differed from the mission the robot held. Fix: at most one pending upload per robot (`uploads_one_pending_per_robot` partial unique index); a second upload gets `aborted`; status updates take an advisory lock per robot.
2. **API read bursts made healthy robots look STALE/OFFLINE.** Heartbeats waited on the same lock as `ListRobots`, which cloned 300 robots while holding it. That made leases fail with "robot is OFFLINE". Fix: heartbeats use their own lock (`liveMu`); the registry is copy-on-write and is cloned outside the lock.
