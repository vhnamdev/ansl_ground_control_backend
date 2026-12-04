#!/usr/bin/env bash
# Captured livox-driver commands, with host-specific values from ros.env.
if [[ ${1:-} == --wait-interface ]]; then
    : "${LIDAR_INTERFACE:?Set LIDAR_INTERFACE in ros.env}"
    : "${LIDAR_HOST_CIDR:?Set LIDAR_HOST_CIDR in ros.env}"
    for i in $(seq 1 60); do
        ip -4 addr show "$LIDAR_INTERFACE" | grep -q "$LIDAR_HOST_CIDR" && exit 0
        sleep 1
    done
    echo "ERROR: $LIDAR_INTERFACE / $LIDAR_HOST_CIDR not ready"
    exit 1
fi
if [[ ${1:-} == --wait-lidar ]]; then
    : "${LIDAR_HOST:?Set LIDAR_HOST in ros.env}"
    for i in $(seq 1 60); do
        ping -c 1 -W 1 "$LIDAR_HOST" >/dev/null 2>&1 && exit 0
        sleep 1
    done
    echo "ERROR: MID360 $LIDAR_HOST not reachable"
    exit 1
fi
# shellcheck disable=SC1091
source /opt/ros/humble/setup.bash &&
# shellcheck disable=SC1091
source "$HOME/ws_livox/install/setup.bash" &&
exec ros2 run livox_ros_driver2 livox_ros_driver2_node --ros-args \
    -r __node:=livox_lidar_publisher \
    -p "user_config_path:=${LIVOX_CONFIG:?Set LIVOX_CONFIG in ros.env}" \
    -p xfer_format:=0 -p multi_topic:=0 -p data_src:=0 -p publish_freq:=10.0 \
    -p output_data_type:=0 -p frame_id:=livox_frame -p cmdline_input_bd_code:=livox0000000001
