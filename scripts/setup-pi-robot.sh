#!/usr/bin/env bash
# Sets up a waypoint-only UGV on a Raspberry Pi (64-bit OS, Pixhawk on USB) from this GCS.
#   1. enrolls the robot unless deploy/robots/<id>.env exists (scripts/enroll-robot.sh)
#   2. finds the Pixhawk under /dev/serial/by-id on the Pi (or use --serial)
#   3. copies the edge binary, key, CA and edge.env (mission control, no LiDAR/SLAM/CA)
#   4. installs and starts the orgcs-edge service (sudo on the Pi asks for its password)
# Starting edge never moves the robot; missions still need the web confirm.
#
# usage:
#   ORGCS_USER=member1 ORGCS_PASSWORD=... scripts/setup-pi-robot.sh <robot-id> <user@pi-host>
#       [--name "UGV 203"] [--serial /dev/serial/by-id/...] [--binary path] [--nats-url tls://...]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
die() { echo "setup-pi: $*" >&2; exit 1; }

[[ $# -ge 2 ]] || die "usage: $0 <robot-id> <user@pi-host> [--name N] [--serial DEV] [--binary PATH] [--nats-url URL]"
ID="$1" PI="$2"; shift 2
[[ "$ID" =~ ^[a-z0-9][a-z0-9-]{1,62}$ ]] || die "robot id must match ^[a-z0-9][a-z0-9-]{1,62}$"
NAME="" SERIAL=""
BINARY="${ORGCS_EDGE_ARM64:-$HOME/.local/state/orgcs-edge-builds/orgcs-edge-arm64-20261221}"
NATS_URL="tls://100.120.103.102:4222"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --name) NAME="$2"; shift 2 ;;
    --serial) SERIAL="$2"; shift 2 ;;
    --binary) BINARY="$2"; shift 2 ;;
    --nats-url) NATS_URL="$2"; shift 2 ;;
    *) die "unknown option $1" ;;
  esac
done
[[ -f "$BINARY" ]] || die "no edge binary at $BINARY (build: cd backend && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o <path> ./cmd/orgcs-edge)"
NAME="${NAME:-${ID^^}}"

echo "== checking $PI"
ARCH="$(ssh "$PI" uname -m)" || die "cannot ssh to $PI"
[[ "$ARCH" == aarch64 ]] || die "Pi reports $ARCH; this binary needs a 64-bit OS (aarch64)"
PI_USER="$(ssh "$PI" id -un)"

if [[ -z "$SERIAL" ]]; then
  mapfile -t DEVS < <(ssh "$PI" 'ls /dev/serial/by-id/ 2>/dev/null' || true)
  [[ ${#DEVS[@]} -eq 1 ]] || die "found ${#DEVS[@]} serial devices on the Pi (${DEVS[*]:-none}); plug in only the Pixhawk or pass --serial"
  SERIAL="/dev/serial/by-id/${DEVS[0]}"
fi
echo "   Pixhawk: $SERIAL"

BUNDLE="$ROOT/deploy/robots"
if [[ ! -f "$BUNDLE/$ID.env" ]]; then
  echo "== enrolling $ID"
  "$ROOT/scripts/enroll-robot.sh" "$ID" --vehicle ugv --name "$NAME" \
    --nats-url "$NATS_URL" --mavlink "serial://$SERIAL"
fi
for f in "$ID.env" "$ID.nk" nats-ca.pem; do
  [[ -f "$BUNDLE/$f" ]] || die "missing $BUNDLE/$f (re-run scripts/enroll-robot.sh $ID)"
done

STAGE="$(mktemp -d)"; trap 'rm -rf "$STAGE"' EXIT
chmod 700 "$STAGE"
# Bundle env with this Pi's port, plus mission control; nothing for LiDAR, SLAM or CA (all off when unset).
grep -v -e '^ORGCS_EDGE_MAVLINK_ENDPOINT=' -e '^ORGCS_EDGE_MAVLINK_CONTROL=' -e '^ORGCS_EDGE_MAVLINK_HEARTBEAT=' \
  "$BUNDLE/$ID.env" > "$STAGE/edge.env"
cat >> "$STAGE/edge.env" <<EOF
ORGCS_EDGE_MAVLINK_ENDPOINT='serial://$SERIAL'
ORGCS_EDGE_MAVLINK_CONTROL='mission'
ORGCS_EDGE_MAVLINK_HEARTBEAT='auto'
EOF
cat > "$STAGE/orgcs-edge.service" <<EOF
[Unit]
Description=ORGCS edge agent ($ID)
Wants=network-online.target
After=network-online.target
[Service]
User=$PI_USER
SupplementaryGroups=dialout
EnvironmentFile=/etc/orgcs/edge.env
ExecStart=/usr/local/bin/orgcs-edge run
Restart=always
RestartSec=3
[Install]
WantedBy=multi-user.target
EOF
cp "$BINARY" "$STAGE/orgcs-edge"
cp "$BUNDLE/$ID.nk" "$BUNDLE/nats-ca.pem" "$STAGE/"

echo "== copying to $PI"
REMOTE="/tmp/orgcs-setup-$ID"
ssh "$PI" "rm -rf $REMOTE && mkdir -m 700 $REMOTE"
scp -q "$STAGE"/* "$PI:$REMOTE/"

echo "== installing (sudo password of $PI_USER may be asked)"
ssh -t "$PI" "set -e
  sudo install -m 755 $REMOTE/orgcs-edge /usr/local/bin/orgcs-edge
  sudo install -d -m 755 /etc/orgcs
  [ -f /etc/orgcs/edge.env ] && sudo cp /etc/orgcs/edge.env /etc/orgcs/edge.env.bak-\$(date +%Y%m%d%H%M%S) || true
  sudo install -m 640 -o root -g $PI_USER $REMOTE/edge.env /etc/orgcs/edge.env
  sudo install -m 600 -o $PI_USER $REMOTE/$ID.nk /etc/orgcs/$ID.nk
  sudo install -m 644 $REMOTE/nats-ca.pem /etc/orgcs/nats-ca.pem
  sudo install -m 644 $REMOTE/orgcs-edge.service /etc/systemd/system/orgcs-edge.service
  sudo usermod -aG dialout $PI_USER
  rm -rf $REMOTE
  sudo systemctl daemon-reload
  sudo systemctl enable orgcs-edge
  sudo systemctl restart orgcs-edge
  sleep 5
  systemctl --no-pager --lines=15 status orgcs-edge || true"

echo "== done: $ID should show ONLINE on the GCS web. Logs: ssh $PI journalctl -u orgcs-edge -f"
