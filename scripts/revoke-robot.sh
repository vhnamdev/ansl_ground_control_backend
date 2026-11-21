#!/usr/bin/env bash
# Revokes an enrolled robot (docs/runbooks/ENROLL_ROBOT.md §5):
#   1. quarantines it in the registry (SetRobotEnabled=false, audited):
#      no lease, no command except STOP, no mission upload
#   2. removes its NATS user and hot-reloads NATS: the live connection is
#      dropped and cannot reconnect
#
# usage: scripts/revoke-robot.sh <robot-id> "<reason>"
# auth: same as enroll-robot.sh (ORGCS_ADMIN_TOKEN or Keycloak admin login).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
API="${ORGCS_API_URL:-http://localhost:8080}"
KC="${KC_URL:-http://localhost:8180}/realms/orgcs/protocol/openid-connect/token"
COMPOSE=(docker compose -f "$ROOT/deploy/compose/docker-compose.yml" --env-file "$ROOT/.env")
die() { echo "revoke: $*" >&2; exit 1; }

[[ $# -eq 2 && -n "$2" ]] || die "usage: $0 <robot-id> \"<reason>\""
ID="$1" REASON="$2"
[[ "$ID" =~ ^[a-z0-9][a-z0-9-]{1,62}$ ]] || die "invalid robot id"

TOKEN="${ORGCS_ADMIN_TOKEN:-}"
if [[ -z "$TOKEN" ]]; then
  TOKEN="$(curl -fsS "$KC" -d grant_type=password -d client_id=orgcs-web \
    -d username="${ORGCS_ADMIN_USER:-admin}" -d password="${ORGCS_ADMIN_PASSWORD:-dev-password}" |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')" || die "no admin token"
fi

body="$(ID="$ID" REASON="$REASON" python3 -c 'import json,os; print(json.dumps({"robotId": os.environ["ID"], "enabled": False, "reason": os.environ["REASON"]}))')"
resp="$(curl -sS -X POST "$API/orgcs.api.v1.FleetService/SetRobotEnabled" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d "$body")"
grep -q '"robot"' <<<"$resp" || die "SetRobotEnabled failed: $resp"
echo "==> $ID quarantined: $REASON (an API-enrolled robot is disconnected now)"
# API-enrolled key (auth callout): revoke it too, so re-enabling the robot
# alone does not let the old seed back in.
resp="$(curl -sS -X POST "$API/orgcs.api.v1.FleetService/RevokeRobotKey" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d "$(ID="$ID" REASON="$REASON" python3 -c 'import json,os; print(json.dumps({"robotId": os.environ["ID"], "reason": os.environ["REASON"]}))')")"
if grep -q '"robot"' <<<"$resp"; then
  echo "==> robot key revoked"
elif ! grep -q '"code":"failed_precondition"' <<<"$resp"; then
  echo "enroll: WARNING: RevokeRobotKey failed: $resp" >&2
fi

LIST="$ROOT/deploy/nats/robots.local"
if [[ -f "$LIST" ]] && grep -q "^$ID " "$LIST"; then
  tmp="$(mktemp "$LIST.XXXXXX")"
  grep -v "^$ID " "$LIST" >"$tmp" || true
  chmod 600 "$tmp" && mv "$tmp" "$LIST"
  (cd "$ROOT" && make -s nats-users >/dev/null)
  if "${COMPOSE[@]}" ps --status running --services 2>/dev/null | grep -qx nats; then
    # Signal from inside the container: "docker kill -s HUP" marks the container
    # as manually stopped, so restart: unless-stopped would not bring NATS
    # back after a host reboot.
    "${COMPOSE[@]}" exec -T nats kill -HUP 1
    # NATS 2.10 cannot hot-reload a changed auth_callout block (its auth_users
    # list changes with robots.local): it logs the failure and keeps the OLD
    # users. Detect that and restart instead (robots reconnect within seconds).
    sleep 1
    if "${COMPOSE[@]}" logs --since 10s nats 2>&1 | grep -q "Failed to reload server configuration"; then
      echo "==> NATS cannot hot-reload this change: restarting NATS (connections drop for a few seconds)"
      "${COMPOSE[@]}" restart nats >/dev/null
    fi
    echo "==> NATS user removed and NATS reloaded"
  else
    echo "==> NATS user removed; restart NATS to apply"
  fi
else
  echo "==> no NATS credential for $ID in robots.local (simulated or already removed)"
fi
rm -f "$ROOT/deploy/robots/$ID.env" "$ROOT/deploy/robots/$ID.nk"
echo "Re-enable later with SetRobotEnabled=true and scripts/enroll-robot.sh (new credential)."
