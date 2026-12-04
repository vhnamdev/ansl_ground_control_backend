#!/bin/bash
# FAST-LIO with a watchdog (systemd unit orgcs-fastlio). orgcs-local-map touches the heartbeat file
# while SLAM is healthy (recent LiDAR cloud, sane speed). If it goes stale after the start-up grace,
# FAST-LIO is killed and this script exits 1, so systemd starts a fresh SLAM session.
HB=/tmp/orgcs-slam-ok GRACE=${GRACE:-25} STALE=${STALE:-4}
rm -f "$HB"
"$HOME/slam_ws/orgcs/run.sh" &
child=$!
trap 'kill -INT $child 2>/dev/null; wait $child; exit 0' TERM INT
start=$(date +%s)
while kill -0 $child 2>/dev/null; do
  sleep 2
  now=$(date +%s)
  [ $((now - start)) -lt "$GRACE" ] && continue
  age=$(( now - $(stat -c %Y "$HB" 2>/dev/null || echo 0) ))
  if [ "$age" -gt "$STALE" ]; then
    echo "SLAM unhealthy for ${age}s: restarting FAST-LIO"
    pkill -INT -P $child; kill -INT $child 2>/dev/null; sleep 3
    for p in $(pgrep -x fastlio_mapping); do  # only ours: another FAST-LIO may run from a different workspace
      case $(readlink /proc/$p/exe) in /home/ansl/slam_ws/*) kill -KILL $p;; esac
    done
    exit 1
  fi
done
exit 1
