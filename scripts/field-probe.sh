#!/usr/bin/env bash
# Field test without the GCS (docs/runbooks/FIRST_PX4_UGV.md §6): runs on the
# robot's companion computer, records the PX4 link through the real mavlink
# adapter, lets the operator mark test moments, and packs everything into one
# .tar.gz to send back.
#
#   ~/orgcs/field-probe.sh            # then type marks, "q" to finish
#
# Listen-only, like the service. The service holds the serial port, so it is
# stopped for the duration and started again on exit (asks for sudo).
set -euo pipefail

BIN="${ORGCS_EDGE_BIN:-/usr/local/bin/orgcs-edge}"
ENV_FILE="${ORGCS_EDGE_ENV:-/etc/orgcs/edge.env}"
DIR="$HOME/orgcs/field-$(date +%Y%m%d-%H%M%S)"
SUDO=(sudo)
[[ -n "${SUDO_ASKPASS:-}" ]] && SUDO=(sudo -A) # askpass helper, e.g. when run over ssh without a tty

ENDPOINT="$(sed -n "s/^ORGCS_EDGE_MAVLINK_ENDPOINT='\(.*\)'$/\1/p" "$ENV_FILE")"
[[ -n "$ENDPOINT" ]] || { echo "no ORGCS_EDGE_MAVLINK_ENDPOINT in $ENV_FILE" >&2; exit 1; }
mkdir -p "$DIR"

restore() {
  [[ -n "${PROBE:-}" ]] && kill "$PROBE" 2>/dev/null && wait "$PROBE" 2>/dev/null || true
  "${SUDO[@]}" systemctl start orgcs-edge && echo "==> orgcs-edge service started again"
  journalctl -u orgcs-edge -b --no-pager -o short-iso >"$DIR/service.log" 2>/dev/null || true
  { uname -a; date -Is; timedatectl 2>/dev/null | grep -E "synchronized|Time zone"; "$BIN" version; echo "endpoint=$ENDPOINT"; } >"$DIR/info.txt"
  tar -czf "$DIR.tar.gz" -C "$(dirname "$DIR")" "$(basename "$DIR")"
  echo
  echo "==> send this file: $DIR.tar.gz ($(du -h "$DIR.tar.gz" | cut -f1))"
}

"${SUDO[@]}" systemctl stop orgcs-edge
trap restore EXIT
"$BIN" probe --mavlink-endpoint "$ENDPOINT" --out "$DIR" >"$DIR/probe.out" 2>&1 &
PROBE=$!
sleep 3
tail -n 3 "$DIR/probe.out"

cat <<'EOF'

Markers: type a label and press Enter (the time is recorded). Suggestions:
  t7 north    nose pointing north by the phone compass (vehicle still for ≥ 10 s)
  t8 east     nose pointing east
  t8 south / t8 west
  t9 start    start pushing the vehicle straight ahead ~5 m
  t9 end
  s           show the current state
  q           finish and pack the logs
EOF
while true; do
  read -r -p "mark> " mark || break
  case "$mark" in
    q | quit) break ;;
    s | "") tail -n 1 "$DIR/probe.out" ;;
    *)
      printf '%s\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%S.%3NZ)" "$mark" >>"$DIR/marks.tsv"
      echo "  recorded: $mark  |  $(tail -n 1 "$DIR/probe.out")"
      ;;
  esac
done
