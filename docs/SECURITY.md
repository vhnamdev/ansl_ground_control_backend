# Security

## 1. Identities

| Principal | Mechanism | Code |
|---|---|---|
| People | Keycloak OIDC: JWT access tokens (RS256). Signature checked against the JWKS, plus `iss`, `exp`, `azp=orgcs-web` | `internal/platform/auth/verifier.go` |
| Robots | One **nkey** per robot (the server keeps only the public key, table `fleet.robot_keys`). NATS asks the fleet service through **auth callout**: only owned, enabled robots get a JWT (1-hour expiry) with ACLs scoped to their `robot_id`. Revoking disconnects the robot at once through the system account. TLS connections | `internal/services/fleet/authcallout.go`, `scripts/enroll-robot.sh` |
| Services | One NATS user per service, allowed only the subjects it needs (`svc-fleet`, `svc-control`…). One Postgres role per service | `scripts/gen-nats-robots.sh`, `00-init.sh` |
| Cameras | Short-lived LiveKit JWTs scoped to exactly one room/camera; viewers can only subscribe, robots can only publish | `internal/services/media` |

`ORGCS_AUTH_MODE=dev` (`dev:<user>` tokens) **is refused when `ORGCS_ENV=production`**. Production also refuses to start with dev passwords, NATS without TLS, or CORS set to `localhost`/`*` (`config.productionChecks`, tested). See [runbooks/PRODUCTION.md](runbooks/PRODUCTION.md).

## 2. Threat model and mitigations

| Threat | Mitigation |
|---|---|
| Stolen token | Access tokens live 5 minutes (realm), refresh through OIDC, tokens are never logged |
| Robot A impersonates robot B | Subject-based NATS ACLs. The server checks `header.robot_id == subject` (`urp.CheckHeader`) |
| A robot sends control commands to itself | ACLs stop robots from publishing to their own `control.*` and `mission.upload` |
| A compromised service drives a robot | Only `svc-control` may publish `control.*`, only `svc-mission` may publish `mission.upload`, only `svc-fleet` writes the registry. Verified: `svc-media` publishing `control.command` is refused by NATS |
| Eavesdropping or tampering between robot and server | NATS TLS 1.3 with a private CA (`make certs`). TLS is mandatory in production |
| Robot credentials leaking from the server | The server stores only public nkeys (or bcrypt for older robots). The seed stays on the robot |
| API floods, stream exhaustion | Per-client-IP rate limits (token bucket + concurrent request cap) answering `resource_exhausted`. Only the gateway may set `X-Forwarded-For`. Max body 4 MiB (services), 8 MB (gateway) |
| Wildcard subscribe/publish | `robot_id` is limited by a regex. Each robot has its own inbox `_INBOX.<id>.>` |
| Command spoofing/replay | Lease + operator + sequence + TTL + skew check on the edge (see SAFETY_BOUNDARY) |
| Races between operators | Atomic lease upsert in one SQL statement. Atomic sequence increments |
| Privilege escalation | RBAC in every handler (`auth.Require`). The admin role has no teleop |
| Robot information leaking between users | Robots you cannot access return `not_found`, same as missing robots. Streams are filtered per message |
| Malicious sensor payloads | NaN/Inf rejected, WGS84 range checks, `max_payload` 1 MB, unregistered robots dropped |
| Slow clients blocking the server | The hub drops slow subscribers. NATS `write_deadline` 2 s. Telemetry is coalesced |
| Malicious plan files | QGC import limited to 5 MiB, typed parsing, unknown items skipped |
| SQL injection | Parameterized queries only. Identifiers go through `pgx.Identifier.Sanitize` |
| Camera exposure | One room per camera, subscribe-only tokens with a 10-minute TTL, opening a camera is audited |

## 3. Known limits (to fix before production)

1. **The NATS user `orgcs-svc` with `>` permissions** still exists for `orgcs all` on dev machines and in the integration tests. No service uses it in Docker. Services can still use the whole JetStream API (`$JS.API.>`).
2. **TLS**: dev runs plain HTTP on `:8080`. Production gets automatic HTTPS (`docker-compose.prod.yml`). LiveKit has no TURN/TLS yet. A VPN for robots is optional (ADR-012). Postgres inside the Docker network does not use TLS.
3. **Audit immutability is enforced only by the application.** The `audit_svc` role owns the tables, so it could UPDATE them in theory. Hardening: an INSERT-only role and a hash chain over the entries.
4. **Simulated cameras** use the LiveKit API key inside the `edge-sim` container (the `lk` CLI mints its own tokens). Real robots use the per-camera `$LIVEKIT_TOKEN` issued by the media service.
5. Rate limits are per IP, not per user. Many people behind one NAT share a limit (tune with `ORGCS_RATE_LIMIT_*`).
6. No SBOM, dependency or license scanning in CI yet (`govulncheck` is in the workflow).

## 4. Reporting vulnerabilities

Contact the project maintainer privately. Do not open public issues for unpatched vulnerabilities.

## 5. Streaming lifecycle hardening (2026-11-25)

All four server streams (WatchFleet, WatchTelemetry, WatchControl, WatchAlerts) reuse the authentication interceptor and authenticated request context. A verified JWT's expiry becomes a context deadline, waking idle streams; a Send guard rejects handoff after expiry. Expiry terminates with `unauthenticated`. Dev identities have no JWT expiry. Frontend checks token validity, shares silent renewal, and bounds authentication retries; persistent authentication/permission rejection stops reconnecting.

Robot visibility is checked on subscription and delivery using the current in-memory fleet registry. Control also checks idle access every 250 ms. Fleet resolves queued events against current registry values; telemetry filters queued state/health/freshness and checks again before send; alerts retain their per-event checks. Losing access to one robot does not expose it through a multi-robot stream, while other permitted robots can continue.

Registry updates propagate through the existing NATS KV watch. These guards reject queued data after local revocation is observed; they do not provide a globally synchronous ownership-to-network transaction or retract bytes already handed to HTTP. No database read is added per event, and no registry lock spans network writes. See the [verification report](reports/2026-11-25-security-phase-c.md) for race/cleanup tests and remaining limits. Source verification does not mean these changes are deployed.
