#!/usr/bin/env bash
# Start the Gazebo team world (GUI) and the UDP bridge for the Go fleet sim.
#   sim/gazebo/run.sh                 # GUI on $DISPLAY (default :0)
#   HEADLESS=1 sim/gazebo/run.sh      # server only
#   FLEET=path/to/fleet.json LISTEN=0.0.0.0:47900 sim/gazebo/run.sh
set -euo pipefail
cd "$(dirname "$0")/../.."
FLEET=${FLEET:-deploy/seed/sim-fleet.json}
LISTEN=${LISTEN:-0.0.0.0:47900}
BUILD=sim/gazebo/build

set +u; source /opt/ros/humble/setup.bash; set -u
export ROS_LOCALHOST_ONLY=1   # bridge topics never leave this machine (real robots share the LAN)
export DISPLAY=${DISPLAY:-:0}

sim/gazebo/fetch_assets.sh   # Fuel meshes + PBR textures, once (needs internet the first time)
world=$(python3 sim/gazebo/gen_world.py --fleet "$FLEET" --out "$BUILD/team.sdf")
# Default GUI: 3rd-person camera on the team's start area, sky-matching background/ambient.
sed -e 's|<camera_pose>.*</camera_pose>|<camera_pose>145 -280 8 0 0.2 1.0</camera_pose>|' \
    -e 's|<ambient_light>.*</ambient_light>|<ambient_light>0.6 0.6 0.65</ambient_light>|' \
    -e 's|<background_color>.*</background_color>|<background_color>0.55 0.72 0.92</background_color>|' \
  /usr/share/ignition/ignition-gazebo6/gui/gui.config > "$BUILD/gui.config"

if [[ ${HEADLESS:-0} == 1 ]]; then
  ign gazebo -s -r "$world" & gz=$!
else
  ign gazebo -r --gui-config "$BUILD/gui.config" "$world" & gz=$!
fi
python3 sim/gazebo/bridge.py --fleet "$FLEET" --listen "$LISTEN" & br=$!

# Bridge first (it sends zero velocity on exit), then Gazebo.
trap 'kill -INT $br 2>/dev/null; wait $br 2>/dev/null; kill $gz 2>/dev/null; wait $gz 2>/dev/null' EXIT INT TERM
wait -n $gz $br
