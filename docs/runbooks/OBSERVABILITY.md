# Monitoring: metrics, logs, traces, alerts

Started by `make up` (profile `obs`), or on its own with `make obs`. Configuration lives in `deploy/observability/`.

| Component | Address | Job |
|---|---|---|
| Grafana 12 | `http://localhost:3001` (`admin` / `GRAFANA_ADMIN_PASSWORD`) | Dashboards, Explore, alerts |
| Prometheus 3 | `http://localhost:9090` | Metrics (30 days), alert rules |
| Loki 3 | internal `loki:3100` | Logs of every container (14 days) |
| Tempo 2 | internal `tempo:4318` (OTLP) | API call traces (72 hours) |
| Alloy | internal | Reads container logs through the Docker socket (read-only), pushes them to Loki |
| nats-exporter, postgres-exporter | internal | NATS / JetStream and Postgres metrics |

Grafana and Prometheus listen only on `ORGCS_OBS_BIND` (default `127.0.0.1`). To look from another machine use `ssh -L 3001:localhost:3001 <gcs>`. Never expose these two ports to the Internet.

## What Prometheus scrapes

| Job | Target | Main metrics |
|---|---|---|
| `orgcs` | 6 services, `:8080/metrics` | `orgcs_rpc_duration_seconds`, `orgcs_rpc_streams_active`, `orgcs_http_rate_limited_total`, `orgcs_nats_messages_total`, `orgcs_control_commands_total`, `orgcs_control_leases_active`, `orgcs_fleet_robots`, Go runtime metrics |
| `gateway` | Caddy `:9180` | `caddy_http_requests_total`, latency |
| `nats` | exporter | `gnatsd_varz_*` (connections, msg/s, slow consumers), JetStream |
| `postgres` | exporter (role `orgcs_monitor`, `pg_monitor` only) | `pg_up`, `pg_stat_activity_count` |
| `keycloak` | `:9000/metrics` | logins, JVM |
| `livekit` | `:6789` | rooms, tracks, packets |

Check `http://localhost:9090/targets`: every target must be `up`.

## Logs

Backend services log JSON (`ORGCS_LOG_JSON=true`). Alloy turns `level` into a label and puts `trace_id` in structured metadata. Some Grafana queries (Explore, Loki):

```logql
{service="control"}                                  # one service
{service=~"fleet|telemetry", level=~"WARN|ERROR"}    # warnings and errors
{service="nats"} |= "Violation"                      # NATS permission violations (bad credentials, wrong subject)
{service=~".+"} | trace_id="<id>"                    # every log line of one trace
```

## Traces

Every unary RPC is a span (`otelconnect`). Long streams such as WatchFleet or StreamTelemetry are not traced. Logs written with the request context carry the `trace_id`; in Grafana open Tempo and click "Logs for this span".

| Variable | Default | Meaning |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://tempo:4318` (compose) | Empty: tracing fully off |
| `OTEL_TRACES_SAMPLER` / `_ARG` | `parentbased_traceidratio` / `1.0` | Sampling ratio. Production: around `0.1`–`0.2` |

If Tempo is down the services keep working; only the spans are lost.

## Alerts

Rules live in `deploy/observability/prometheus/rules/orgcs.yml`. See them at `http://localhost:9090/alerts` or in Grafana under Alerting, Alert rules.

| Rule | Fires when |
|---|---|
| `TargetDown` | A component cannot be scraped for 1 minute |
| `APIHighErrorRate` | More than 5 % of RPCs fail server-side (internal/unknown/unavailable) over 5 minutes |
| `APISlow` | p95 above 500 ms for 10 minutes |
| `RateLimiterRejecting` | The rate limiter blocks more than 1 req/s for 5 minutes |
| `RobotMessagesRejected` | A robot sends bad frames, a wrong version, or is not registered |
| `ControlCommandsFailing` | Commands refused, expired or failed in the last 10 minutes |
| `NATSSlowConsumers` | NATS drops slow clients |
| `PostgresDown`, `PostgresConnectionsHigh` | Database down, or more than 80 % of connections in use |

**No notification channel yet.** Once someone is on call, add a contact point in Grafana (Telegram, email…) or Alertmanager. Reload rules after editing with `curl -X POST localhost:9090/-/reload`.

## Dashboard

The `ORGCS Overview` dashboard is provisioned from `deploy/observability/grafana/dashboards/orgcs-overview.json`. Edits made in the UI are not saved. To change it: edit in the UI, export as JSON, overwrite that file and restart Grafana.
