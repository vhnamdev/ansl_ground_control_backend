# Running in production

For a GCS server that other people reach through a domain, or a machine deployed in the field. An internal lab only needs section 1 (replace every dev password).

## 1. Secrets

```bash
scripts/gen-secrets.sh --production --domain gcs.example.org --auth-domain auth.example.org \
  [--app-origin https://app.example.org]    # where the frontend is served, default https://<domain>
```

The script:
- Writes `.env` (mode 600) with a random value for every password, secret and key.
- Sets `ORGCS_ENV=production` and makes NATS accept TLS only.
- Writes `deploy/keycloak/realm-orgcs.prod.json`:
  - same roles, groups and clients as the dev realm;
  - redirect URIs for your domain;
  - **password grant disabled**;
  - **no dev users**.
- Prints a one-time password for `admin`. On first login Keycloak forces a password change and 2FA setup.

Keep an offline copy of `.env` somewhere safe. Losing it means losing the database passwords. Never commit it.

A production process **refuses to start** if any of these hold (`config.productionChecks`, tested):
- a dev password is still in use;
- NATS is not `tls://`;
- CORS is `localhost` or `*`;
- `ORGCS_AUTH_MODE=dev`.

## 2. NATS certificate for robots

```bash
# Names/IPs robots use to reach NATS (appended to .env)
echo 'ORGCS_TLS_SANS=DNS:gcs.example.org,IP:203.0.113.10' >> .env
make certs-renew
```

`deploy/certs/ca.pem` goes into every robot's configuration bundle. `ca-key.pem` **never leaves this machine**. The server certificate is valid for 2 years, the CA for 10. Reissue with `make certs-renew`; robots need no update.

## 3. Running

Requirements:
- Two domains pointing at this machine.
- Ports 80/443 open for Let's Encrypt.
- Ports 4222/tcp (robots), 7881/tcp and 7882/udp (LiveKit media) open as needed.
- `LIVEKIT_NODE_IP` in `.env` set to an IP browsers can reach.

```bash
make prod-up       # docker-compose.yml + docker-compose.prod.yml, profiles app + obs
make prod-ps
```

| Dev | Production |
|---|---|
| API `http://:8080` | `https://<domain>`, automatic certificate, HSTS |
| Keycloak `start-dev` on `:8180` | `start` behind Caddy at `https://<auth-domain>`. `/admin` is blocked from outside (use `ssh -L 8180:...` into the container network) |
| LiveKit signalling `:7880` | `wss://<domain>/rtc` through Caddy |
| NATS accepts plaintext | TLS only |
| Postgres, S3, NATS monitoring, Keycloak ports open on the host | Closed, internal only |
| Simulator | Not running |

Without public DNS (isolated field network):
- Add `tls internal` to both sites in `deploy/caddy/Caddyfile.prod`.
- Install Caddy's root CA (`docker compose exec gateway cat /data/caddy/pki/authorities/local/root.crt`) on the operators' machines.

Verified on 2026-11-20 on the GCS machine with `gcs.localhost` / `auth.localhost` (internal certificates):
- 6 services healthy in production mode;
- HTTPS with HSTS;
- Keycloak issuer on the right domain, `/admin` returns 404, password grant refused;
- ports 8080, 5432, 8180, 8222, 8333, 7880 closed;
- NATS `tls_required`;
- UGV 201 reconnected on its own with its nkey over TLS.

Not yet tried with a real domain and Let's Encrypt.

## 4. Robots over the Internet

NATS TLS with nkeys is enough for robots to connect safely over an untrusted network. For an extra layer (ADR-012), put robots and the GCS in WireGuard or Tailscale and open 4222 only on the VPN interface. Then enroll with `--nats-url tls://<VPN-IP>:4222` and add that IP to `ORGCS_TLS_SANS`.

## 5. After startup

- `make smoke` does not work in production because the password grant is off. Check through the frontend, or get a token through the browser login flow.
- Enroll robots as their owner: `ORGCS_TOKEN=<member token> ORGCS_API_URL=https://gcs.example.org scripts/enroll-robot.sh ...`
- Monitoring: [OBSERVABILITY.md](OBSERVABILITY.md). Backups: [OPERATIONS.md](OPERATIONS.md#backup-and-restore).

Still missing:
- TURN for LiveKit when browsers sit behind strict NAT;
- an alert notification channel;
- automated backups.
