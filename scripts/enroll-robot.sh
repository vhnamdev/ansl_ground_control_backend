#!/usr/bin/env bash
# Enrolls a real robot end to end (docs/runbooks/ENROLL_ROBOT.md). Run it as
# the MEMBER who will own the robot (spec §7.2: whoever registers a robot
# owns it; admins cannot register robots).
#
# Default (--auth nkey, API enrollment):
#   1. FleetService.RegisterRobot (you become the owner; audited)
#   2. creates an nkey pair; only the public key leaves this machine
#   3. FleetService.SetRobotKey: NATS admits the robot through the fleet
#      service's auth callout. No NATS config change, no reload.
#   4. writes the robot bundle in deploy/robots/ (mode 600):
#        <id>.env       edge agent configuration
#        <id>.nk        nkey seed (SECRET)
#        nats-ca.pem    CA that signed the NATS server certificate
#
# --existing-key <U...>: register a key that is already on the robot (no new
#   bundle, nothing to copy). If the robot was enrolled the old way, its line
#   in deploy/nats/robots.local is removed and NATS reloaded, so its current
#   connection drops and it reconnects through the callout (migration).
#
# --auth password (legacy, operators with access to this server only): a
#   static NATS user in deploy/nats/robots.local, bcrypt hash only.
#
# Re-running for an existing robot rotates its key (the old one is
# disconnected immediately).
#
# usage:
#   scripts/enroll-robot.sh <robot-id> --vehicle ugv|usv|uav [--name "UGV 201"]
#       [--site lab-a] [--model px4-rover] [--tags pilot,px4]
#       [--nats-url tls://192.168.1.10:4222[,tls://100.x.y.z:4222]]
#       [--mavlink serial:///dev/ttyACM0] [--auth nkey|password]
#       [--existing-key U...]
#
# auth: ORGCS_TOKEN, or a Keycloak password grant with ORGCS_USER /
# ORGCS_PASSWORD (dev default: member1 / dev-password).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
API="${ORGCS_API_URL:-http://localhost:8080}"
KC="${KC_URL:-http://localhost:8180}/realms/orgcs/protocol/openid-connect/token"
COMPOSE=(docker compose -f "$ROOT/deploy/compose/docker-compose.yml" --env-file "$ROOT/.env")

die() { echo "enroll: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null || die "missing tool: $1"; }
need curl; need python3; need openssl

[[ $# -ge 1 ]] || die "usage: $0 <robot-id> --vehicle ugv|usv|uav [options]"
ID="$1"; shift
[[ "$ID" =~ ^[a-z0-9][a-z0-9-]{1,62}$ ]] || die "robot id must match ^[a-z0-9][a-z0-9-]{1,62}$"

VEHICLE="" NAME="" SITE="lab-a" MODEL="" TAGS="" EXISTING=""
NATS_URL="${ORGCS_ROBOT_NATS_URL:-tls://localhost:4222}"
MAVLINK="serial:///dev/ttyACM0"
AUTH="nkey"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --vehicle) VEHICLE="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    --site) SITE="$2"; shift 2 ;;
    --groups) echo "enroll: --groups is ignored (access is per robot now: ShareRobot)" >&2; shift 2 ;;
    --model) MODEL="$2"; shift 2 ;;
    --tags) TAGS="$2"; shift 2 ;;
    --nats-url) NATS_URL="$2"; shift 2 ;;
    --mavlink) MAVLINK="$2"; shift 2 ;;
    --auth) AUTH="$2"; shift 2 ;;
    --existing-key) EXISTING="$2"; shift 2 ;;
    *) die "unknown option $1" ;;
  esac
done
case "$VEHICLE" in ugv | usv | uav) ;; *) die "--vehicle must be ugv, usv or uav" ;; esac
case "$AUTH" in nkey | password) ;; *) die "--auth must be nkey or password" ;; esac
[[ -z "$EXISTING" || "$EXISTING" =~ ^U[A-Z2-7]{55}$ ]] || die "--existing-key must be a NATS user public key (U + 55 chars)"
[[ -z "$EXISTING" || "$AUTH" == nkey ]] || die "--existing-key needs --auth nkey"
CA="$ROOT/deploy/certs/ca.pem"
if [[ "$NATS_URL" == *nats://* ]]; then
  echo "enroll: WARNING: $NATS_URL is plaintext. It works only while ORGCS_NATS_ALLOW_PLAINTEXT=true;" >&2
  echo "        use tls://host:4222 (production refuses plaintext)." >&2
fi
if [[ "$NATS_URL" == *tls://* && ! -f "$CA" ]]; then
  die "no $CA: run 'make certs' first"
fi
NAME="${NAME:-$ID}"
for v in "$NAME" "$SITE" "$MODEL" "$TAGS" "$NATS_URL" "$MAVLINK"; do
  [[ "$v" == *"'"* || "$v" == *$'\n'* ]] && die "values must not contain single quotes or newlines: $v"
done
if grep -q "\"robot_id\": \"$ID\"" "$ROOT/deploy/seed/sim-fleet.json"; then
  die "$ID is a simulated robot id; pick another id for real hardware"
fi

# --- member token ---------------------------------------------------------------
TOKEN="${ORGCS_TOKEN:-${ORGCS_ADMIN_TOKEN:-}}"
if [[ -z "$TOKEN" ]]; then
  TOKEN="$(curl -fsS "$KC" -d grant_type=password -d client_id=orgcs-web \
    -d username="${ORGCS_USER:-member1}" -d password="${ORGCS_PASSWORD:-dev-password}" |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')" ||
    die "could not get a token from Keycloak (set ORGCS_TOKEN, or ORGCS_USER/ORGCS_PASSWORD of the owning member)"
fi
api() { # api <method> <json-body>
  curl -sS -X POST "$API/orgcs.api.v1.FleetService/$1" -H "Authorization: Bearer $TOKEN" \
    -H 'Content-Type: application/json' -d "$2"
}

# --- 1. registry ----------------------------------------------------------------
body="$(ID="$ID" NAME="$NAME" VT="$VEHICLE" MODEL="$MODEL" SITE="$SITE" TAGS="$TAGS" python3 -c '
import json, os
split = lambda s: [x for x in s.split(",") if x]
print(json.dumps({"robotId": os.environ["ID"], "displayName": os.environ["NAME"],
  "vehicleType": "VEHICLE_TYPE_" + os.environ["VT"].upper(), "model": os.environ["MODEL"],
  "site": os.environ["SITE"], "tags": split(os.environ["TAGS"])}))')"
resp="$(api RegisterRobot "$body")"
if grep -q '"code":"already_exists"' <<<"$resp"; then
  echo "==> $ID already registered: setting a new credential (you must be its owner)"
elif grep -q '"robot"' <<<"$resp"; then
  echo "==> registered $ID ($VEHICLE, site $SITE); you are its owner"
elif grep -q '"code":"permission_denied"' <<<"$resp"; then
  die "RegisterRobot refused: log in as the member who will own the robot (admins cannot register robots): $resp"
else
  die "RegisterRobot failed: $resp"
fi

LIST="$ROOT/deploy/nats/robots.local"
SEED_FILE="$ROOT/deploy/robots/$ID.nk"
reload_nats() {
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
    echo "==> NATS reloaded"
  else
    echo "==> NATS not running here; restart it to load deploy/nats/auth.conf"
  fi
}
drop_static_user() { # removes $ID from robots.local; returns 0 if it was there
  [[ -f "$LIST" ]] && grep -q "^$ID " "$LIST" || return 1
  tmp="$(mktemp "$LIST.XXXXXX")"
  grep -v "^$ID " "$LIST" >"$tmp" || true
  chmod 600 "$tmp" && mv "$tmp" "$LIST"
}

# --- 2+3. credential ----------------------------------------------------------------
PASS=""
if [[ "$AUTH" == nkey ]]; then
  if [[ -n "$EXISTING" ]]; then
    PUB="$EXISTING"
  else
    mkdir -p "$ROOT/deploy/robots" && chmod 700 "$ROOT/deploy/robots"
    EDGE_BIN="$ROOT/backend/bin/orgcs-edge"
    if [[ ! -x "$EDGE_BIN" ]]; then
      echo "==> building backend/bin/orgcs-edge (for keygen)"
      (cd "$ROOT" && make -s build >/dev/null)
    fi
    [[ -e "$SEED_FILE" ]] && unlink "$SEED_FILE"
    PUB="$("$EDGE_BIN" keygen "$SEED_FILE")"
    [[ "$PUB" =~ ^U[A-Z2-7]{55}$ ]] || die "keygen failed"
  fi
  resp="$(api SetRobotKey "{\"robotId\":\"$ID\",\"publicNkey\":\"$PUB\"}")"
  grep -q '"robot"' <<<"$resp" || die "SetRobotKey failed: $resp"
  echo "==> key registered: NATS admits $ID through the fleet service (auth callout)"
  if drop_static_user; then
    echo "==> $ID was a static NATS user (robots.local): removing it; the robot reconnects through the callout"
    reload_nats
  fi
  [[ -n "$EXISTING" ]] && { echo "==> done (existing key: nothing to install on the robot)"; exit 0; }
else
  mkdir -p "$ROOT/deploy/robots" && chmod 700 "$ROOT/deploy/robots"
  touch "$LIST" && chmod 600 "$LIST"
  ORGCS_BIN="$ROOT/backend/bin/orgcs"
  if [[ ! -x "$ORGCS_BIN" ]]; then
    echo "==> building backend/bin/orgcs (for bcrypt)"
    (cd "$ROOT" && make -s build >/dev/null)
  fi
  PASS="$(openssl rand -base64 48 | tr -dc 'A-Za-z0-9' | head -c 40)"
  [[ ${#PASS} -ge 32 ]] || die "password generation failed"
  LINE="$ID $(printf '%s\n' "$PASS" | "$ORGCS_BIN" hash-password)"
  [[ -e "$SEED_FILE" ]] && unlink "$SEED_FILE"
  drop_static_user || true
  printf '%s\n' "$LINE" >>"$LIST"
  reload_nats
fi

# --- 4. robot bundle ------------------------------------------------------------
ENV_FILE="$ROOT/deploy/robots/$ID.env"
umask 077
[[ -f "$CA" ]] && cp "$CA" "$ROOT/deploy/robots/nats-ca.pem"
{
  echo "# Edge agent config for $ID — generated $(date -u +%Y-%m-%dT%H:%M:%SZ) by scripts/enroll-robot.sh"
  echo "# SECRET bundle: install on the robot (docs/runbooks/ENROLL_ROBOT.md), then"
  echo "# delete the copies here. Losing it means re-running enroll (rotates the credential)."
  echo "# Values are single-quoted: valid for bash \"source\" and systemd EnvironmentFile."
  echo "ORGCS_EDGE_ROBOT_ID='$ID'"
  echo "ORGCS_EDGE_DISPLAY_NAME='$NAME'"
  echo "ORGCS_EDGE_VEHICLE='$VEHICLE'"
  echo "ORGCS_EDGE_ADAPTER='mavlink'"
  echo "ORGCS_EDGE_MAVLINK_ENDPOINT='$MAVLINK'"
  echo "ORGCS_NATS_URL='$NATS_URL'"
  if [[ "$AUTH" == nkey ]]; then
    echo "ORGCS_NATS_NKEY_FILE='/etc/orgcs/$ID.nk'"
  else
    echo "ORGCS_NATS_USER='$ID'"
    echo "ORGCS_NATS_PASSWORD='$PASS'"
  fi
  [[ -f "$CA" ]] && echo "ORGCS_NATS_CA_FILE='/etc/orgcs/nats-ca.pem'"
} >"$ENV_FILE"
echo "==> wrote robot bundle in deploy/robots/: $ID.env$([[ "$AUTH" == nkey ]] && echo " $ID.nk") nats-ca.pem (mode 600)"
echo
echo "Install on the robot (paths match the env file):"
echo "  scp deploy/robots/{$ID.env,$([[ "$AUTH" == nkey ]] && echo "$ID.nk,")nats-ca.pem} <robot>:"
echo "  ssh <robot> 'sudo install -d -m 750 -o root -g \$USER /etc/orgcs && \\"
echo "    sudo install -m 640 -o root -g \$USER $ID.env /etc/orgcs/edge.env && \\"
[[ "$AUTH" == nkey ]] && echo "    sudo install -m 640 -o root -g \$USER $ID.nk /etc/orgcs/$ID.nk && \\"
echo "    sudo install -m 644 nats-ca.pem /etc/orgcs/nats-ca.pem && rm $ID.env $([[ "$AUTH" == nkey ]] && echo "$ID.nk ")nats-ca.pem && \\"
echo "    sudo systemctl restart orgcs-edge'"
