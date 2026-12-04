#!/usr/bin/env bash
# Repository bridge unit command, with the kit's installed Python path.
# shellcheck disable=SC1091
source /opt/ros/humble/setup.bash && exec python3 /opt/orgcs/orgcs-lidar-bridge.py
