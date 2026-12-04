# orgcs_local_map

On-robot 2D occupancy-grid mapper for the indoor (no-GPS) map. Pure numpy, no SLAM/PCL deps.

Inputs (FAST-LIO): `/cloud_registered` (PointCloud2, world frame `camera_init`) and `/Odometry`.
Per scan (max 5 Hz): keep points with z in [band_min, band_max] relative to the body and horizontal range in
[min_range, max_range], random-downsample to max_points, ray-trace free space (half-cell steps) and mark end cells
occupied, in a log-odds grid (hit +0.85, miss -0.4, clamp +-4; occupied p>0.65, free p<0.35).

Output: UDP to the edge agent, little-endian `OLM2` datagrams (header 40 bytes: magic, u32 map_seq, f32 res, f32 origin_x,
f32 origin_y, u32 w, u32 h, f32 pose_x, f32 pose_y, f32 yaw; then zlib of w*h bytes 0 unknown/1 free/2 occupied).
- Pose-only (w=h=0, no payload) at 5 Hz. map_seq in it is the last full-grid seq (0 before the first).
- Full grid at 1 Hz when changed, cropped to known cells (+1 margin); if > 60000 bytes it is downsampled 2x
  (occupied > free > unknown) and resolution_m doubled until it fits. An entirely unknown grid is sent in full.
- Odometry stamp going backwards by > 1 s is treated as a new SLAM session: grid cleared, map_seq restarts at 1.

## ROS parameters
`cloud_topic` `/cloud_registered`, `odom_topic` `/Odometry`, `udp_host` 127.0.0.1, `udp_port` 47802,
`resolution_m` 0.10, `extent_m` 200, `band_min_m` -0.35, `band_max_m` 1.2, `min_range_m` 0.3, `max_range_m` 25,
`max_points` 3000, `scan_rate_hz` 5, `pose_rate_hz` 5, `map_rate_hz` 1, `reset_udp_port` 47804 (0 disables).

## Install
    sudo mkdir -p /opt/orgcs/local_map
    sudo cp local_map_core.py orgcs_local_map.py /opt/orgcs/local_map/
    sudo cp orgcs-local-map.service /etc/systemd/system/
    sudo systemctl daemon-reload && sudo systemctl enable --now orgcs-local-map

## Tests
`python3 -m unittest -v test_local_map_core` (core, no ROS). `smoke_test.py` (needs ROS sourced):
`ROS_DOMAIN_ID=87 ROS_LOCALHOST_ONLY=1 python3 smoke_test.py` (uses UDP port 47811).

## Odometry stream OOD1 (SLAM -> PX4 external vision)

Param `ev_enabled` (default true), `ev_udp_port` (default 47803, host = `udp_host`). One datagram per `/Odometry`
message (no rate limit), little-endian, 64 bytes: `0 "OOD1"`, `4 u64 stamp_us` (header stamp), `12 u8 reset_counter`
(bumped on the new-session grid reset), `13..15 zero`, `16 f32 px,py,pz` (FLU world `camera_init`, m),
`28 f32 qw,qx,qy,qz` (body in world), `44 f32 vx,vy,vz` (the Odometry twist; FAST-LIO does not fill it, so it is 0,
and if it is it would be world frame), `56 f32 pos_var` (mean of pose covariance x/y/z diagonal, NaN if 0/absent),
`60 f32 quality` (100). The edge (`ORGCS_EDGE_EV_MODE=off|observe|send`, `ORGCS_EDGE_EV_UDP`, `ORGCS_EDGE_EV_ORIGIN`)
consumes it; default off, observe never writes to PX4.

## Clear the 2D local map

The optional non-blocking control socket binds only to `127.0.0.1:reset_udp_port` and is polled at 5 Hz.
Only the exact four-byte datagram `OLMR` clears the occupancy grid; other datagrams are ignored.
A reset immediately sends a full unknown grid (when a pose is available), then new scans fill it in.
The map sequence continues increasing. FAST-LIO, the SLAM frame, PX4 position, and OOD1
`reset_counter` are unchanged; this is independent of the new-SLAM-session reset above.

With `ORGCS_EDGE_LOCALMAP_UDP` enabled, the edge advertises `RESET_LOCAL_MAP` and sends `OLMR` to
`ORGCS_EDGE_LOCALMAP_RESET_UDP` (default `127.0.0.1:47804`; explicitly empty disables the control).
It requires an operator lease and works armed or disarmed. APPLIED confirms the UDP send;
Team explore also waits for a full grid received at least 1.2 s later (6 s timeout) before recording home.
Older edges without this capability continue without clearing their maps, with an explanation step.
