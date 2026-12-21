#!/usr/bin/env bash
# Read-only field pre-flight for the two UGVs (run on the GCS, robots powered and on the network).
# Checks the failures seen in past field runs: LiDAR Ethernet down -> no CA -> no motion in AUTO
# (2026-12-12), CA serial link to the Pixhawk dead (2026-12-07), services not up after a NUC reboot,
# camera pipeline, GPS/arming state, stale telemetry. Changes nothing.
# Usage: scripts/field-preflight.sh [ugv-201=100.123.80.81] [ugv-202=100.102.188.78]
set -uo pipefail
robots=("$@")
[[ $# -eq 0 ]] && robots=(ugv-201=100.123.80.81 ugv-202=100.102.188.78)
fail=0
ok() { printf '  \033[32mOK\033[0m   %s\n' "$*"; }
bad() { printf '  \033[31mFAIL\033[0m %s\n' "$*"; fail=1; }
warn() { printf '  \033[33mWARN\033[0m %s\n' "$*"; }

for pair in "${robots[@]}"; do
  id=${pair%%=*} host=${pair#*=}
  echo "== $id ($host)"
  if ! out=$(ssh -o BatchMode=yes -o ConnectTimeout=8 "ansl@$host" 'bash -s' <<'REMOTE'
for i in enp88s0 eno1; do [ -e /sys/class/net/$i ] && echo "lidar_if $i $(cat /sys/class/net/$i/carrier 2>/dev/null)"; done
for u in orgcs-edge livox-driver nuc-reactive-ca ca-serial-bridge orgcs-lidar-bridge orgcs-health orgcs-fieldlog; do
  echo "unit $u $(systemctl is-active $u 2>/dev/null)"; done
ls /dev/serial/by-id/ 2>/dev/null | grep -q Auterion && echo "pixhawk yes" || echo "pixhawk no"
ls /dev/serial/by-id/ 2>/dev/null | grep -qi FTDI && echo "ftdi yes" || echo "ftdi no"
j=$(journalctl -u ca-serial-bridge --since "-10 s" --no-pager 2>/dev/null)
echo "bridge_tx $(grep -c 'TX seq' <<<"$j") $(grep -cE 'TX failed|Write timeout' <<<"$j")"
echo "bridge_status $(grep -oE 'status=[A-Z_]+' <<<"$j" | tail -1 | cut -d= -f2)"
pgrep -f "gst-launch-1.0 -q" >/dev/null && echo "camera yes" || echo "camera no"
echo "disk $(df --output=pcent / | tail -1 | tr -d ' %')"
timedatectl show -p NTPSynchronized --value 2>/dev/null | sed 's/^/ntp /'
echo "uptime $(cut -d. -f1 /proc/uptime)"
REMOTE
  ); then bad "SSH unreachable (power, Wi-Fi or Tailscale)"; continue; fi
  while read -r k a b c; do
    case $k in
      lidar_if) [[ $b == 1 ]] && ok "LiDAR Ethernet $a link up" || bad "LiDAR Ethernet $a NO-CARRIER: check LiDAR power and cable (CA cannot run, robot will not move in AUTO)";;
      unit) [[ $b == active ]] && ok "$a active" || bad "$a $b";;
      pixhawk) [[ $a == yes ]] && ok "Pixhawk USB present" || bad "Pixhawk USB missing";;
      ftdi) [[ $a == yes ]] && ok "CA FTDI adapter present" || bad "CA FTDI adapter missing (CA link to Pixhawk)";;
      bridge_tx) if [[ $a -gt 0 && $b -eq 0 ]]; then ok "CA bridge sending to the Pixhawk ($a status lines / 10 s)"; else bad "CA bridge to Pixhawk: $a sends, $b write failures in 10 s (check FTDI wires to TELEM2)"; fi;;
      bridge_status) case ${a:-} in ""|INVALID) bad "CA status ${a:-none}: no valid LiDAR/CA (robot will not move in AUTO)";; *) ok "CA status $a";; esac;;
      camera) [[ $a == yes ]] && ok "camera pipeline running" || warn "camera pipeline not running";;
      disk) [[ $a -lt 90 ]] && ok "NUC disk ${a}%" || warn "NUC disk ${a}%";;
      ntp) [[ $a == yes ]] && ok "clock synchronized" || warn "clock not NTP-synchronized";;
      uptime) [[ $a -lt 300 ]] && warn "NUC booted ${a}s ago: services may still be starting, re-run in a minute";;
    esac
  done <<<"$out"
done

echo "== GCS view (latest telemetry)"
while read -r id age armed mode pos batt; do
  [[ $age -le 5 ]] && ok "$id telemetry fresh (${age}s), mode $mode, armed=$armed" || bad "$id telemetry stale (${age}s)"
  [[ $armed == f ]] || warn "$id is ARMED"
  [[ $pos == t ]] && ok "$id position valid" || warn "$id position not valid (no GPS fix outdoors? SLAM indoors?)"
  [[ $batt -ge 30 ]] && ok "$id battery ${batt}%" || warn "$id battery ${batt}%"
done < <(docker exec orgcs-postgres-1 psql -U orgcs -d orgcs -At -F' ' -c "select robot_id, round(extract(epoch from now()-time))::int, armed, mode, position_valid, round(battery_percent::numeric) from (select distinct on (robot_id) * from telemetry.state_samples where time > now() - interval '1 hour' order by robot_id, time desc) s" 2>/dev/null)
exit $fail
