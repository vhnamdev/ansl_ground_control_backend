# Livox and FAST-LIO handoff

The snapshots show `~/ws_livox` and `~/slam_ws`. They show the Livox launch
arguments and installed service chain. They do not include source revisions,
build logs or SDK build options. Obtain those missing build artifacts from
the lab owner before completing a fresh install. The captured live `run.sh`
and active `mid360_pc2.yaml` are now supplied by this kit.
Keep the revision list and dirty patches with the robot's private build record.
No download URL is assumed here.

Read [BUILD-STEPS.txt](BUILD-STEPS.txt). The installer prints it. It never runs
these builds or installs dependencies. Ubuntu 22.04, ROS 2 Humble, Python NumPy,
ROS Python message packages, PCL/Eigen and the recovered source dependencies
must already be available. Use the recovered source README for SDK installation
and revision-specific build commands. Run workspace builds as `ROBOT_USER`.

The driver must publish `/livox/lidar` as `sensor_msgs/msg/PointCloud2` and
`/livox/imu` at the configured domain. The reference launch uses `xfer_format=0`,
`multi_topic=0`, `data_src=0`, `publish_freq=10.0`, `output_data_type=0` and
`frame_id=livox_frame`. The unit retains these arguments.

Copy [MID360_config.json.template](MID360_config.json.template) to the NUC.
Replace all placeholders there. Match all four host receive addresses to the
dedicated Ethernet interface. Use the actual MID360 address. Keep the reference
ports unless the recovered driver requires a change. Install the completed file
as `/etc/orgcs/MID360_config.json`, root owned and readable by the service group.
The installer does not write this host-specific file. It does not change network
configuration. Configure the static interface address before starting Livox.
Set the same interface, CIDR and sensor address in `/etc/orgcs/ros.env`.

The installer writes three files to `$ROBOT_HOME/slam_ws/orgcs/`, all owned
by the robot user:

- `run_fastlio.sh`: copied unchanged from the repository's
  `edge/ros/orgcs_local_map/run_fastlio.sh`, the exact watchdog used on the live
  robots (MD5 `c37dcdc9d28c9ab8749ffa67c625fbf1`).
- `run.sh`: [run.sh.template](run.sh.template) is identical to the live launch
  scripts except `ROS_DOMAIN_ID=@ROS_DOMAIN_ID@`. The captures differ only in
  domain 42/43. The launch sources Humble and both workspace overlays, then
  loads `mid360_pc2.yaml` with RViz off and filters reflectivity log lines.
- [mid360_pc2.yaml](mid360_pc2.yaml): verbatim active config from the `ugv-202`
  capture, identical on both robots. It uses `lidar_type: 4` for PointCloud2,
  `/livox/lidar`, `/livox/imu`, blind range 0.5 m, scan rate 10, timestamp unit 3,
  360 degree field of view, range 100 m and disabled PCD saving.

`mid360.reference.yaml` is an unused stock comparison file with `lidar_type: 1`.
Do not substitute it for the active YAML. Source revisions and build patches
remain required handoffs; having the launch files does not supply the binaries.

Keep a single driver and a single FAST-LIO instance for this workspace.
The mapper and watchdog share `/tmp/orgcs-slam-ok`. Do not add `PrivateTmp` to
those two units. Edge can retain its own `PrivateTmp`. The exact watchdog retains a `/home/ansl/slam_ws/*` forced-kill path match;
see [VERIFICATION.md](../../VERIFICATION.md) for other-login acceptance. It waits 25 s
at startup. A stale heartbeat for more than 4 s restarts FAST-LIO. Mapper health
requires a recent cloud and plausible speed. It sends vision at 25 Hz and stops
healthy vision output on a stale cloud or diverged pose.

Use one ROS domain for all four ROS services AND the owner-managed CA stack
on a robot. The snapshots use 42 and 43. Domains must be distinct between robots
because they share Wi-Fi. `--ros-domain-id` is mandatory. The installer renders
`run.sh` and new `ros.env` with that same value. An existing `ros.env` must
already have exactly one matching ROS_DOMAIN_ID assignment; otherwise the
installer refuses before changing files. Edit it explicitly before retrying.
The local map and LiDAR bridge inherit the domain from their units' shared
`EnvironmentFile=/etc/orgcs/ros.env`. CA configuration remains its owner's step.

Start Livox first. Then check the data, not just `systemctl is-active`:

```bash
source /opt/ros/humble/setup.bash
source "$HOME/ws_livox/install/setup.bash"
export ROS_DOMAIN_ID='<chosen-domain>'
ros2 topic type /livox/lidar
ros2 topic hz /livox/lidar
ros2 topic hz /livox/imu
```

Stop each `topic hz` command after observing samples. Start FAST-LIO and the
mapper. Check `/cloud_registered` and `/Odometry`. A stationary pose must stay
bounded. Check that `/tmp/orgcs-slam-ok` is fresh. See the root kit guide for
the UDP, web map and navigation checks.

Livox may remain active after a cable reconnect while publishing no data.
The reference reports that a NUC reboot was needed to recover. Stop the test
and disarm before recovery. A service watchdog for this failure is not supplied.
Every FAST-LIO restart changes the SLAM frame. Discard old waypoints and
re-establish any map alignment before navigation.

The owner's `~/pf_ca_ws` is a separate install and acceptance step. This kit
does not read, build, edit, stop or enable it. Obtain its tested artifacts,
serial wiring and startup procedure from its owner. Verify CA health, obstacle
behavior and physical stopping before any powered wheel test. A local map or
LiDAR display alone does not prove CA is working.
