# Local development

## Tools

| Tool | Used for | Install |
|---|---|---|
| Docker + Compose v2 | Infrastructure and the full stack | Required |
| Go ≥ 1.26 | Building and testing the backend | https://go.dev/dl (installing into `~/.local/go` without sudo works) |
| buf, protoc-gen-go, protoc-gen-connect-go | Only when changing `.proto` files | `go install github.com/bufbuild/buf/cmd/buf@v1.50.0 google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6 connectrpc.com/connect/cmd/protoc-gen-connect-go@v1.18.1` |

## Three ways to run

**A. Everything in Docker** (closest to production)

```bash
cp .env.example .env
make up && make smoke
make logs            # follow the logs
make down            # stop, data is kept
```

**B. Backend on the host, infrastructure in Docker** (fastest edit loop)

```bash
make infra
make run-backend-devauth          # :8080, "dev:<user>" tokens
make run-sim                      # second terminal
```

Use `make run-backend` for real Keycloak tokens.

**C. One service on its own**

```bash
cd backend && go run ./cmd/orgcs telemetry      # reads ORGCS_* from the environment
```

## Simulated robots

`deploy/seed/sim-fleet.json` defines 5 robots around Hoan Kiem lake:

| Robot | Type | Notes |
|---|---|---|
| `ugv-001` | UGV | Normal |
| `ugv-002` | UGV | 28 % battery, loses GPS for 8 s every 60 s (alert tests) |
| `usv-001` | USV | Water current |
| `uav-001` | UAV | — |
| `ugv-101` | UGV | Owned by member2, 5 % packet loss, 150 ms latency (isolation and bad-network tests) |

Fault injection fields: `gps_dropout_every`, `gps_dropout_duration`, `drop_percent`, `latency`, `current_east_mps`, `current_north_mps`, `battery_percent`.

Simulated charging: `charge_rate_pps` (%/s) and `charge_limit_percent` (cap, default 100). Robots charge only while disarmed and stationary (UAVs must have landed), so a long-running stack never drains to 0 %. The seed charges 0.05 %/s (0 → 100 % in about 33 minutes). `ugv-002` is capped at 30 % so there is always a low-battery robot for tests.

## Quick scenario with curl (dev auth)

```bash
api(){ curl -s -X POST "localhost:8080/orgcs.api.v1.$1" -H "Authorization: Bearer dev:$2" -H 'Content-Type: application/json' -d "${3:-{\}}"; echo; }
LEASE=$(api ControlService/AcquireLease member1 '{"robotId":"ugv-001"}' | jq -r .lease.leaseId)
api ControlService/IssueCommand member1 "{\"robotId\":\"ugv-001\",\"leaseId\":\"$LEASE\",\"confirmed\":true,\"arm\":{}}"
api ControlService/IssueCommand member1 "{\"robotId\":\"ugv-001\",\"leaseId\":\"$LEASE\",\"confirmed\":true,\"setMode\":{\"mode\":\"MANUAL\"}}"
for i in $(seq 30); do api ControlService/SendSetpoint member1 "{\"robotId\":\"ugv-001\",\"leaseId\":\"$LEASE\",\"setpoint\":{\"frame\":\"FRAME_BODY_FLU\",\"linearMps\":{\"x\":1.5},\"angularRadps\":{\"z\":0.3}}}" >/dev/null; sleep 0.1; done
api TelemetryService/GetLatestStates member1 '{"robotIds":["ugv-001"]}'   # after ~0.5 s: mode HOLD, watchdogTripped
```

## Adding a service or an RPC

1. Edit `proto/orgcs/api/v1/*.proto`, run `make proto` (Go) and `make proto-ts` (TS).
2. Implement the handler in `backend/internal/services/<svc>/handler.go`. The first line is always `auth.Require(ctx, perm)`; for robots use `fleetview.Authorize`.
3. Audit every state-changing action (`auditlog.Entry`).
4. Unit-test the pure logic and add a `test/integration` scenario when safety is involved.
5. Update `docs/API.md`.

## Resetting data

```bash
docker compose -f deploy/compose/docker-compose.yml --env-file .env --profile app --profile sim down -v
```
