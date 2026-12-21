#!/bin/bash
# FAST-LIO with a watchdog (systemd unit orgcs-fastlio). orgcs-local-map touches the heartbeat file
# while SLAM is healthy (recent LiDAR cloud, sane speed). If it goes stale after the start-up grace,
# FAST-LIO is killed and this script exits 1, so systemd starts a fresh SLAM session.
HB=${HB:-/tmp/orgcs-slam-ok} RUN=${RUN:-$HOME/slam_ws/orgcs/run.sh} FIRST_MAX=${FIRST_MAX:-300} GRACE=${GRACE:-25} STALE=${STALE:-4}
rm -f "$HB"
"$RUN" &
child=$!
trap 'kill -INT $child 2>/dev/null; wait $child; exit 0' TERM INT
start=$(date +%s) last_wait=0
restart() {
  echo "$1: restarting FAST-LIO"
  pkill -INT -P $child; kill -INT $child 2>/dev/null; sleep 3
  for p in $(pgrep -x fastlio_mapping); do  # only ours: another FAST-LIO may run from a different workspace
    case $(readlink /proc/$p/exe) in /home/ansl/slam_ws/*) kill -KILL $p;; esac
  done
  exit 1
}
while kill -0 $child 2>/dev/null; do
  sleep 2
  now=$(date +%s)
  [ $((now - start)) -lt "$GRACE" ] && continue
  # No heartbeat yet = SLAM never became healthy this session (e.g. LiDAR off): restarting would only
  # discard the session again, so wait for the first heartbeat instead.
  if ! mtime=$(stat -c %Y "$HB" 2>/dev/null); then
    [ $((now - start)) -gt "$FIRST_MAX" ] && restart "no healthy SLAM for $((now - start))s since start"
    [ $((now - last_wait)) -ge 60 ] && { echo "waiting for first healthy SLAM (no heartbeat yet)"; last_wait=$now; }
    continue
  fi
  age=$((now - mtime))
  if [ "$age" -gt "$STALE" ]; then
    restart "SLAM unhealthy for ${age}s"
  fi
done
exit 1
