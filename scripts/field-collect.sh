#!/usr/bin/env bash
# Field data collection for the two UGVs (run on the GCS). Read-only for the robots' control:
# it only records ROS topics on the NUCs and copies logs/DB rows afterwards.
#
#   scripts/field-collect.sh start <label> [--raw]   start ROS bag recording on every reachable NUC
#   scripts/field-collect.sh stop                    stop the bags, then download everything + plots
#   scripts/field-collect.sh export <label> <since> <until>   past window (UTC ISO, e.g. 2026-12-12T08:40:00Z):
#                                                    GCS rows + NUC journals (no bag), then plots
#
# Output: /home/ansl/hoang_nam_workplace/field-data/<YYYYMMDD-HHMM>-<label>/
#   <robot>/bag/            ROS 2 bag: SLAM odometry, local map, nav, CA, health topics
#                           (+ raw LiDAR and the SLAM point cloud with --raw: large, ~1 GB / 10 min)
#   <robot>/journal-*.log   edge, CA, CA bridge, nav, FAST-LIO, local map, LiDAR logs of the run
#   gcs/*.csv               telemetry (1 Hz), robot events, operator/team/swarm audit, mission uploads
# PX4 flight logs (ulog) are not included: they need the edge stopped while disarmed (ask Claude).
set -uo pipefail
ROBOTS=(ugv-201=100.123.80.81 ugv-202=100.102.188.78)
ROOT=/home/ansl/hoang_nam_workplace/field-data
STATE=$ROOT/.active
cmd=${1:-}

collect() {
  local run=$1 since=$2 until=$3 out=$ROOT/$1
  for pair in "${ROBOTS[@]}"; do
    id=${pair%%=*} host=${pair#*=}
    remote "$host" true </dev/null 2>/dev/null || { echo "$id: unreachable, nothing downloaded"; continue; }
    remote "$host" RUN="$run" SINCE="$since" UNTIL="$until" 'bash -s' <<'REMOTE'
dir=~/field-data/$RUN; [ -d "$dir" ] || mkdir -p "$dir"
if [ -f "$dir/bag.pid" ]; then p=$(cat "$dir/bag.pid"); pkill -INT -P "$p" 2>/dev/null; kill -INT "$p" 2>/dev/null
  for i in $(seq 1 20); do kill -0 "$p" 2>/dev/null || break; sleep 0.5; done; fi
s=$(date -d "$SINCE" '+%Y-%m-%d %H:%M:%S'); u=$(date -d "${UNTIL:-now}" '+%Y-%m-%d %H:%M:%S')
for unit in orgcs-edge ca-serial-bridge nuc-reactive-ca orgcs-nav orgcs-fastlio orgcs-local-map livox-driver orgcs-health; do
  journalctl -u $unit --since "$s" --until "$u" --no-pager >"$dir/journal-$unit.log" 2>/dev/null; done
REMOTE
    mkdir -p "$out/$id"
    rsync -a "ansl@$host:field-data/$run/" "$out/$id/" && echo "$id: downloaded $(du -sh "$out/$id" | cut -f1)"
  done
  q() { docker exec orgcs-postgres-1 psql -U orgcs -d orgcs -c "\\copy ($1) to stdout with csv header" >"$out/gcs/$2.csv"; }
  win() { local c=$1; echo "$c > '$since'::timestamptz${until:+ and $c < '$until'::timestamptz}"; }
  q "select time, robot_id, latitude_deg, longitude_deg, heading_deg, ground_speed_mps, battery_percent, mode, armed, position_valid from telemetry.state_samples where $(win time) order by time" telemetry
  q "select received_at, robot_id, severity, code, message from audit.robot_events where $(win received_at) order by received_at" robot_events
  q "select time, actor_name, action, robot_id, outcome, reason, details from audit.entries where $(win time) and action not like 'user.%' order by time" audit
  q "select requested_at, updated_at, robot_id, status, reason, mission_id, version from mission.uploads where $(win requested_at) order by requested_at" mission_uploads
  python3 "$(dirname "$0")/field-plot.py" "$out" || echo "plots failed (data kept)"
  echo "Done: $out"; du -sh "$out"
}
  

remote() { ssh -o BatchMode=yes -o ConnectTimeout=8 "ansl@$1" "${@:2}"; }

case $cmd in
start)
  label=${2:?usage: start <label> [--raw]}
  raw=${3:-}
  [[ -f $STATE ]] && { echo "A run is already active: $(cat "$STATE"). Stop it first."; exit 1; }
  run="$(date +%Y%m%d-%H%M)-${label//[^A-Za-z0-9_-]/_}"
  mkdir -p "$ROOT/$run/gcs"
  printf '%s %s\n' "$run" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$STATE"
  for pair in "${ROBOTS[@]}"; do
    id=${pair%%=*} host=${pair#*=}
    if ! remote "$host" true </dev/null 2>/dev/null; then echo "$id: unreachable, not recorded"; continue; fi
    remote "$host" RUN="$run" RAW="$raw" 'bash -s' <<'REMOTE'
# no 'set -u': the ROS setup scripts reference unset variables
dir=~/field-data/$RUN; mkdir -p "$dir"
# The stack's ROS domain (ugv-201 = 42, ugv-202 = 43) is set in its unit/launch files.
dom=$(grep -hoE 'ROS_DOMAIN_ID=[0-9]+' ~/slam_ws/orgcs/run_fastlio.sh /etc/systemd/system/orgcs-fastlio.service /etc/systemd/system/nuc-reactive-ca.service 2>/dev/null | head -1 | cut -d= -f2)
source /opt/ros/humble/setup.bash 2>/dev/null; [ -f ~/slam_ws/install/setup.bash ] && source ~/slam_ws/install/setup.bash
export ROS_DOMAIN_ID=${dom:-0}
prof=/home/ansl/p5e_b1_dds_diagnostic_20261020/fastdds_udp_only.xml   # same DDS profile as the CA stack
[ -f "$prof" ] && export FASTRTPS_DEFAULT_PROFILES_FILE=$prof FASTDDS_DEFAULT_PROFILES_FILE=$prof
topics=$(timeout 15 ros2 topic list --no-daemon 2>/dev/null)
keep='Odometry|orgcs|nav|ca|CA|reactive|docking|health|local_map|map$|tf'
[ "$RAW" = "--raw" ] && keep="$keep|livox|cloud_registered"
sel=$(grep -E "$keep" <<<"$topics" | grep -vE '/parameter_events|/rosout' | tr '\n' ' ')
[ "$RAW" = "--raw" ] || sel=$(tr ' ' '\n' <<<"$sel" | grep -vE 'livox/lidar|cloud_registered' | tr '\n' ' ')
sel=$(echo $sel)   # trim: an empty selection must stay empty
echo "$sel" >"$dir/topics.txt"
date -u +%Y-%m-%dT%H:%M:%SZ >"$dir/start.txt"
if [ -z "$sel" ]; then echo "$(hostname): no SLAM/CA topics on domain ${ROS_DOMAIN_ID} (LiDAR off or stack not started?): only logs will be collected"; exit 0; fi
setsid nohup ros2 bag record -o "$dir/bag" $sel >"$dir/bag.log" 2>&1 </dev/null &
echo $! >"$dir/bag.pid"
sleep 2; kill -0 "$(cat "$dir/bag.pid")" 2>/dev/null && echo "$(hostname): recording $(wc -w <<<"$sel") topics (domain ${ROS_DOMAIN_ID})" || { echo "$(hostname): bag failed:"; tail -3 "$dir/bag.log"; }
REMOTE
  done
  echo "Run $run started. When done: scripts/field-collect.sh stop"
  ;;
stop)
  [[ -f $STATE ]] || { echo "No active run."; exit 1; }
  read -r run since <"$STATE"
  collect "$run" "$since" ""
  rm -f "$STATE"
  ;;
export)
  label=${2:?usage: export <label> <since> <until>}; since=${3:?since}; until=${4:?until}
  run="$(date -u -d "$since" +%Y%m%d-%H%M)-${label//[^A-Za-z0-9_-]/_}"
  mkdir -p "$ROOT/$run/gcs"
  collect "$run" "$since" "$until"
  ;;
*) sed -n '2,15p' "$0"; exit 1;;
esac
