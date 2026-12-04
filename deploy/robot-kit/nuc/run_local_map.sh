#!/usr/bin/env bash
# Same command as the captured orgcs-local-map ExecStart.
# shellcheck disable=SC1091
source /opt/ros/humble/setup.bash && exec python3 /opt/orgcs/local_map/orgcs_local_map.py
