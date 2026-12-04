# Operations

## Health

| Endpoint | Meaning |
|---|---|
| `GET /healthz` (every service, port 8080 inside the container) | Process is alive |
| `GET /readyz` | DB + NATS OK. Returns 503 with details per dependency |
| `GET /metrics` | Prometheus |
| `http://<nats>:8222/varz`, `/connz`, `/jsz` | NATS and JetStream |

Dashboards, logs, traces and alert rules: [OBSERVABILITY.md](OBSERVABILITY.md). Production: [PRODUCTION.md](PRODUCTION.md).

## Metrics worth alerting on

| Metric | Condition | Meaning |
|---|---|---|
| `orgcs_fleet_robots{connectivity="CONNECTIVITY_OFFLINE"}` | rising | A robot lost its connection |
| `rate(orgcs_nats_messages_total{result="rejected"}[5m])` | > 0 for a while | A robot sends bad data (malformed frames, spoofing) |
| `rate(orgcs_nats_messages_total{result="unregistered"}[5m])` | > 0 | An unenrolled device is connected |
| `orgcs_control_commands_total{status="COMMAND_STATUS_EXPIRED"}` | rising | The link to a robot returns no ACKs |
| `histogram_quantile(0.99, rate(orgcs_rpc_duration_seconds_bucket[5m]))` | > 250 ms | Slow API |
| Log `audit publish failed` | present | JetStream trouble, audit records may be lost |

## Common problems

| Symptom | Check |
|---|---|
| Robot stays `NEVER_SEEN` | Is it registered? Are its NATS credentials right (`/connz`)? Does `vehicle_type` match the registry? Fleet log: `announce from unregistered robot` |
| Every command gets `REJECT_REASON_EXPIRED` | The robot clock is more than 2 s off. Run chrony or NTP |
| `NO_LEASE` while the UI holds the lease | The edge has not received the grant yet (wait ≤ 2 s) or the lease expired because it was not renewed |
| Black video | Does `lk room list` show a publisher? Is `LIVEKIT_NODE_IP` right? Is UDP 7882 open? |
| `unauthenticated: ... issuer` | `ORGCS_OIDC_ISSUER` must match the URL the browser logs in with (`KC_HOSTNAME`) |
| Telemetry history not written | Log `history flush failed`. Does today's partition exist (created every hour)? |

## Backup and restore

```bash
# Postgres (all schemas)
docker compose -f deploy/compose/docker-compose.yml --env-file .env exec -T postgres \
  pg_dump -U orgcs -Fc orgcs > orgcs-$(date +%F).dump
# restore
docker compose ... exec -T postgres pg_restore -U orgcs -d orgcs --clean < orgcs-YYYY-MM-DD.dump
# JetStream (AUDIT, ROBOT_EVENTS streams) and KV
nats stream backup AUDIT ./backup/AUDIT   # needs the nats CLI
```

The `fleet_registry` KV bucket needs no backup: fleet rebuilds it from the database on startup. Keycloak: export the realm (`kc.sh export`).

## Upgrades

1. `make images VERSION=x.y.z`.
2. Migrations run when a service starts. An advisory lock keeps it safe with several replicas. Migrations are forward-only; restore a backup to roll the database back.
3. Rolling order: audit, fleet, the other services, gateway. Edge agents can be upgraded independently since URP v1 stays backward compatible under the buf breaking rules.
