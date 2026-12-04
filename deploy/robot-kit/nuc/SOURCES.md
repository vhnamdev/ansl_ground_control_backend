# Source provenance

Run the installer from a repository checkout. It resolves the repository root
from its own `deploy/robot-kit/nuc/` location, independently of the caller's cwd.
There is no vendored mapper or kit-specific FAST-LIO watchdog.

| Installed artifact | Source and handling |
|---|---|
| `/opt/orgcs/local_map/orgcs_local_map.py` and `local_map_core.py` | `edge/ros/orgcs_local_map/`, copied unchanged, including `127.0.0.1` defaults. Tests run against that same directory. |
| `$ROBOT_HOME/slam_ws/orgcs/run_fastlio.sh` | `edge/ros/orgcs_local_map/run_fastlio.sh`, copied unchanged. MD5 `c37dcdc9d28c9ab8749ffa67c625fbf1`, matching the captured live watchdog. |
| `$ROBOT_HOME/slam_ws/orgcs/run.sh` | `slam/run.sh.template`, identical to `reference/ugv-20{1,2}/slam-run.sh` except the domain token, rendered from required `--ros-domain-id`. |
| `$ROBOT_HOME/slam_ws/orgcs/mid360_pc2.yaml` | Verbatim `reference/ugv-202/mid360_pc2.yaml`, identical on both live robots; contains no host data. |
| `/opt/orgcs/orgcs-lidar-bridge.py` | Unmodified copy of `deploy/edge/orgcs-lidar-bridge.py`; numeric loopback default retained. |

The three `slam_ws/orgcs/` files are owned by the robot user. The FAST-LIO unit
starts the watchdog at that location, as in the captured live units.

Other NUC script and command review:

- `run_local_map.sh` runs the captured mapper ExecStart command without added
  ROS arguments. Its unit supplies the domain via the shared `ros.env`.
- `run_livox.sh` packages the captured two 60-attempt network waits and exact
  Livox ROS launch arguments. Interface, host CIDR, sensor address, home and
  config path use variables. The waits remain separate ExecStartPre commands,
  followed by the captured three-second settling delay. The JSON is configured
  at `/etc/orgcs/MID360_config.json` rather than inside the workspace install.
- `run_lidar_bridge.sh` mirrors the command in the repository's
  `deploy/edge/orgcs-lidar-bridge.service`, with the kit's installed Python path.
  Neither captured `nuc-config.txt` includes a live bridge unit. The kit binds
  its unit to Livox and uses the shared domain rather than the repository
  example unit's independent domain.
- `install.sh` and `test_install.py` are kit-specific offline tooling. There is
  no live installer counterpart in the snapshots.

The Edge unit retains the captured command, resource limits, hardening and
state drop-in, with an updated description and parameterized user. The optional
`video` group from ugv-202 is omitted for this camera-less kit. ROS wrappers
package captured inline commands and retain their `/bin/bash -lc` invocation;
the kit uses EnvironmentFile and explicit
HOME where needed. See [VERIFICATION.md](../VERIFICATION.md) for all hardware
validation still required, including the exact watchdog's cleanup-path limit.
