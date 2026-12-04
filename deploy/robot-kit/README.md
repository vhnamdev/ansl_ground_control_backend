# Reproducible UGV install kit

This kit captures the shared setup of the two lab UGVs from 2026-12-04.
Run these steps on a new robot with a local operator. Keep it disarmed and
inhibit propulsion during setup. Lift the wheels before a powered bench test.
The web STOP button is not a physical emergency stop.

Hardware assumptions: Pixhawk 6X (FMUv6X), the lab's custom Simulink steering
and motor app, the matching ESC/servo wiring, an Intel x86-64 NUC, USB between
NUC and Pixhawk, and a Livox MID-360 on dedicated Ethernet. The NUC base image
is Ubuntu 22.04 with ROS 2 Humble and the required build/runtime packages.
Use the power module, battery, compass and GPS fitted to this vehicle.
RC is optional for Web Manual, but configure and test it if fitted.
The owner's CA stack uses a separate UART. Never assign that port to Edge.

Do the steps in order: firmware, common parameters, vehicle calibration and
outputs, NUC files, GCS enrollment, then disarmed integration checks. A powered
wheel test comes last. There is no automatic flash, calibration, networking,
enrollment, CA installation or movement in the installer.

| Automatic in this kit | Per robot or supplied by the lab |
|---|---|
| Generate common params and full difference audit | Calibrate sensors, compass, battery, radio and outputs |
| Check Edge SHA and install binary, mapper, bridge and units | Supply trusted binary digest, firmware and matching authority key |
| Preserve env files after checking the ROS domain; back up replacements | Fill ID, serial path, NATS, fixed origin and network values on the NUC |
| Enable units; create the Edge state-dir drop-in | Recover and build the exact Livox/FAST-LIO sources; launch files are supplied |
| Edge NAV_AUTO selects a profile once running | Enroll as the owner; verify health and physical behavior |

Kit-specific files live here; the installer also reads the canonical mapper and
watchdog from `edge/ros/orgcs_local_map/` in the same repository checkout. `reference/` is ignored. It contains host-specific
snapshots and may hold private installation records. Keep secrets, host-specific
network addresses and private hostnames out of the rest of this kit. Numeric
loopback addresses such as `127.0.0.1` are intentional local defaults. Fill
templates on the NUC under `/etc/orgcs`. Never commit a completed template,
firmware image, nkey seed or manual-authority key.

1. Prepare the record and recovery files.

   Identify the new Pixhawk and NUC. Record hardware, cabling, ROS domain and
   exact artifact hashes privately. Export that Pixhawk's full QGC parameters.
   Save its known-good recovery firmware. Back up existing `/etc/orgcs`, Edge
   binary, units and enabled/active service state. Preserve `/var/lib/orgcs`
   if this NUC already has configuration or frame state. Do not copy another
   robot's frame alignment. Check clock synchronization with `timedatectl`.

   The source snapshots are under `reference/ugv-201/` and `reference/ugv-202/`.
   Each has a full 878-parameter dump plus NUC and SLAM configuration. The kit
   has 403 common parameters and 71 differences under the documented policy.
   To reproduce the generated files from the repo root:

   ```bash
   python3 deploy/robot-kit/px4/make_common.py --self-test
   python3 deploy/robot-kit/px4/make_common.py \
     deploy/robot-kit/reference/ugv-201/px4-parameters.params \
     deploy/robot-kit/reference/ugv-202/px4-parameters.params \
     --label-a ugv-201 --label-b ugv-202
   ```

   Other pairs of QGC dumps are accepted. Inputs must each describe one
   system/component. Duplicate, malformed and nonfinite entries fail. Review
   changed counts and the generated audit before using a new baseline.

2. Flash firmware.

   Follow [firmware/README.md](firmware/README.md). Use the `87e046b0…` image:
   PX4 1.14.3, Simulink app and EKF2 origin fix. Confirm the full trusted SHA,
   free the USB port, flash with `flash_generic.py`, require CRC verification,
   and compare `ver all` with the build record. The binary is not in this repo.
   The current snapshots do not prove which image is running on either donor.

3. Load the common PX4 parameters.

   Keep Edge stopped. Use QGC on the intended Pixhawk. Read
   [px4/per-vehicle.md](px4/per-vehicle.md), then load
   [px4/common.params](px4/common.params) in Parameters → Tools → Load from file.
   Confirm the selected vehicle; QGC file target columns are placeholders.
   Wait for saves, reboot disarmed, and export/read back the parameters.
   Resolve every missing/rejected name or unexpected value before continuing.
   This baseline requires custom airframe 50005. It retains shared gains,
   arming/failsafe and circuit-breaker values from the lab. Review these for
   the same hardware. Do not use this file as generic PX4 rover defaults.

   The baseline is the indoor SLAM profile. Once Edge runs with
   `ORGCS_EDGE_NAV_AUTO=true` and `ORGCS_EDGE_EV_MODE=send`, it may rewrite
   these eight parameters. Do not diagnose their later changes as drift:

   | Parameter | SLAM | GPS |
   |---|---|---|
   | EKF2_GPS_CTRL | 0 | 7 |
   | EKF2_MAG_TYPE | 5 | 1 |
   | EKF2_HGT_REF | 3 | 1 |
   | EKF2_EV_CTRL | 11 | 15 |
   | EKF2_EV_DELAY | 80 ms | 0 ms |
   | NAV_ACC_RAD | 0.4 m | 0.3 m |
   | EKF2_NOAID_TOUT | 1000000 us | 5000000 us |
   | SYS_HAS_GPS | 0 | 1 |

   Edge requires good GPS for 10 s: 3D fix, at least 8 satellites and horizontal
   accuracy at most 2 m. Otherwise it can select healthy SLAM after 10 s.
   It verifies each parameter write, reboots PX4 and waits through a 60 s
   cooldown. Each write requires fresh disarmed evidence. GPS mode suppresses
   vision forwarding. Automatic outdoor switching has not been field-verified
   in the supplied evidence. Test both sources disarmed on the new robot.

4. Set up this vehicle's calibration and outputs.

   Run QGC accelerometer, gyro, level and compass calibration. Set board and
   external compass orientation for the actual mounting. Check sensor IDs and
   priorities. Do not import donor `CAL_*`, rotations or thermal coefficients.
   Configure battery cells, voltage/current scaling and thresholds for the
   installed pack and power module. Verify against a meter and known supply.

   Trace each ESC and steering-servo wire. Set `PWM_MAIN_FUNCn` for those pins.
   Set neutral/disarmed/failsafe PWM, limits, rates and `PWM_MAIN_REV` for this
   hardware. Check direction with wheels lifted at the later bench step.
   The second donor uses a different steering pin because its M1 pin is broken.
   Never copy its workaround or either donor's reversal mask blindly.
   `HEADING_D` also differs. Agree the gain for this chassis and verify it.

   If RC is fitted, calibrate its endpoints, trims and direction. Set channel
   maps and `COM_FLTMODE1..6`. Verify mode, kill and arm switches. With RC off,
   Web Manual must receive fresh typed RC OFF evidence. Unknown is not OFF.
   Assign `MAV_SYS_ID` when sharing a MAVLink network. A direct isolated USB
   link may retain the board's ID. Set Edge's sysid filter to match if needed.
   Export the completed parameter set and compare it with the common baseline.

5. Install the NUC files.

   Obtain the approved Linux x86-64 Edge binary and its full SHA from the build
   manifest. It must support manual-v2, vision, nav-auto, map reset and frame
   state. Build it from the approved repo snapshot if needed:

   ```bash
   cd backend
   GOOS=linux GOARCH=amd64 go build -o /tmp/orgcs-edge ./cmd/orgcs-edge
   sha256sum /tmp/orgcs-edge
   ```

   Copy the repository checkout (including `edge/ros/orgcs_local_map/`) and the
   binary to the new NUC. The kit alone is not a standalone installer. No dependencies are added
   by this installer. Read [nuc/slam/README.md](nuc/slam/README.md) and recover
   the missing tested workspace sources first. The active FAST-LIO launch
   script and YAML are supplied under `nuc/slam/`.
   Preview every install action, then apply the same inputs as root:

   ```bash
   ROBOT_USER='<NUC-login>'
   EDGE_BINARY='<local-path-to-binary>'
   EDGE_SHA256='<trusted-full-digest>'
   deploy/robot-kit/nuc/install.sh --dry-run \
     --robot-user "$ROBOT_USER" --ros-domain-id 42 \
     --edge-binary "$EDGE_BINARY" --edge-sha256 "$EDGE_SHA256"
   sudo deploy/robot-kit/nuc/install.sh --apply \
     --robot-user "$ROBOT_USER" --ros-domain-id 42 \
     --edge-binary "$EDGE_BINARY" --edge-sha256 "$EDGE_SHA256"
   ```

   The `--ros-domain-id` flag is required. Pick a distinct ROS domain for each
   robot because they share Wi-Fi (the references use 42 and 43). Livox,
   FAST-LIO, the local map, LiDAR bridge and the owner-managed CA stack must
   all use that robot's domain. The installer uses the login's
   actual home. It refuses non-root apply and active kit services. It checks
   the supplied SHA, adds `dialout`, installs files atomically and backs up
   replaced files as `.bak-<timestamp>`. Repeated identical installs skip file
   replacement. Existing `edge.env` and `ros.env` are preserved; a missing,
   duplicate or different ROS_DOMAIN_ID in an existing `ros.env` refuses the
   install before changes. Edit that file explicitly to match the required
   flag. An explicit
   `--edge-env <path>` replaces Edge config with a backup. Newly copied templates
   still need editing. The installer does not execute the Edge binary.

   It installs the repository mapper files unchanged into `/opt/orgcs/local_map/`.
   It installs the exact repository `run_fastlio.sh`, rendered `run.sh` and
   verbatim `mid360_pc2.yaml` into `$ROBOT_HOME/slam_ws/orgcs/`, owned by the
   robot user. The FAST-LIO unit starts that watchdog there, as on the live
   robots. See [VERIFICATION.md](VERIFICATION.md) for the unchanged watchdog
   cleanup-path limitation when using a different login.

   Inspect `/etc/orgcs/edge.env` and `ros.env` locally. Fill every `<...>` value.
   Use the firmware's exact fixed origin, not an invented GPS coordinate.
   Keep local UDP sockets on IPv4 loopback. Match the mapper's ports to Edge.
   Install the firmware-matched manual key as `/etc/orgcs/manual-authority.key`,
   owned by `ROBOT_USER`, mode `0600`. Never print it. The old lab key was
   reported exposed; obtain a reviewed matching key/firmware bundle from the
   owner before production use. Do not invent a replacement key for this image.

   The units retain the captured dependency chain and Edge hardening.
   `StateDirectory=orgcs` permits persistent state under `/var/lib/orgcs`.
   The stale telemetry-only unit description is corrected. Home paths and
   ROS domains are parameterized. The captured network waits and ROS commands
   are packaged in small wrappers; Livox launch arguments remain unchanged.
   The camera-less service needs `dialout`; the donor's optional `video` group
   is omitted. The web LiDAR bridge is included from the repo. Its unit shares
   the chosen domain and starts with Livox. See [nuc/SOURCES.md](nuc/SOURCES.md).

   The installer runs `daemon-reload` and `enable`. It does **not** start or
   restart services. Finish configuration and enrollment before starting or
   rebooting. Review `systemctl cat` for all five units and any pre-existing
   drop-ins. Check Edge's state-dir drop-in. No unit may point at a donor home.

   Have the CA owner install and verify `~/pf_ca_ws` separately. The installer
   never accesses it. Set its ROS_DOMAIN_ID to the same value supplied to the
   installer. Its correct wiring, startup, obstacle behavior and
   physical stop must be verified before the powered bench check.

6. Enroll with the GCS as the member who owns the robot.

   Use [ENROLL_ROBOT.md](../../docs/runbooks/ENROLL_ROBOT.md). On the server,
   configure robot-facing TLS NATS URLs and the CA. Register the unique immutable
   robot ID as its owning member. Admin registration is not the owner workflow.
   Create a one-time enrollment code with `FleetService.CreateEnrollmentCode`.
   On the new NUC, within ten minutes, run:

   ```bash
   sudo orgcs-edge enroll --server 'https://<GCS-address>' --code '<one-time-code>'
   ```

   This creates a per-robot nkey locally. Only its public key leaves the NUC.
   It writes the nkey and CA and updates only ID/NATS settings in an existing
   `edge.env`. Preserve the kit's adapter, control, origin and UDP settings.
   Make a protected local backup of an existing env before enrollment too.
   The root-run command creates a root-only seed. Change its owner to the
   service user, keeping `0600`, so Edge can read it. Ensure the env is
   `root:<service-group> 0640` and `/etc/orgcs` is group-traversable (`0750`).
   The CA certificate can be public-readable. Verify ownership with `stat`.

   The supported alternative is `scripts/enroll-robot.sh` on the GCS host.
   Use the owning member's token and explicit robot ID, TLS NATS URL and serial
   path. It writes a secret bundle to `deploy/robots/` on that host. That is
   existing tooling, outside this kit. Transfer its nkey and CA securely.
   Merge its ID/NATS fields into the kit env; do not replace the whole kit env.
   Re-enrollment rotates the old key. Remove the staging seed after transfer.
   Never reuse a donor nkey. No NATS reload is needed for ordinary nkey enrollment.

7. Run first checks while disarmed.

   Confirm QGC has released USB. Confirm no placeholder remains. Start Livox,
   FAST-LIO, mapper and LiDAR bridge after the workspace checks above. Then
   start Edge. Starting Livox pulls in its enabled dependents. Inspect:

   ```bash
   sudo systemctl start livox-driver
   sudo systemctl start orgcs-fastlio orgcs-local-map orgcs-lidar-bridge
   sudo systemctl start orgcs-edge
   systemctl status livox-driver orgcs-fastlio orgcs-local-map orgcs-lidar-bridge orgcs-edge
   journalctl -u orgcs-edge -u orgcs-fastlio -u orgcs-local-map -n 80 --no-pager
   ```

   Require all of these results before moving on:

   | Check | Expected evidence |
   |---|---|
   | Identity and heartbeat | Web/Fleet ONLINE under only the new ID. Fresh PX4 heartbeat, rover type, disarmed. Stable serial path. No TLS/auth or key-handshake error. |
   | manual-v2 handshake | Fresh typed RC state and a nonzero receiver epoch. Correct capabilities. Select/Enable alone never arms. |
   | SLAM | Recent PointCloud2, `/cloud_registered` and `/Odometry`. Bounded stationary pose. Fresh watchdog heartbeat. No restart loop. |
   | Local map | The robot's web Indoor map tile receives a fresh grid and pose. LiDAR overlay also updates. Verify the map shape against the room. |
   | Map reset | With an operator lease, clear the local map and observe a new empty grid followed by new scans. SLAM session and PX4 pose stay unchanged. |
   | Indoor navigation | With GPS unavailable and healthy SLAM, `nav_source` becomes `slam`. Position becomes valid. Origin and heading match this firmware/session. |
   | Outdoor navigation | With connected GPS and sustained good fix, `nav_source` becomes `gps`. Verify parameter readback, reboot/reconnect and vision suppression. Return indoors and repeat SLAM selection. |
   | State directory | `/var/lib/orgcs` belongs to the service user. No read-only filesystem errors. Any loaded old alignment is stale until deliberately reapplied. |

   Allow the documented switch/reboot/cooldown time. A failed or unknown source
   blocks acceptance. Do not disable preflight checks to obtain a green badge.
   GPS unplugged indoors is a valid SLAM case. Reconnect and verify it outdoors.
   SLAM restart changes the frame. Clear old routes; re-establish alignment if
   used. A map reset clears only the 2D grid and does not reset the SLAM frame.

8. Do the separate wheels-lifted Web Manual test.

   Keep a local operator at the physical kill. Confirm CA and propulsion setup.
   While still disarmed, acquire a lease, select Manual and check neutral output.
   The correct profile is `manual-v2`, with `MANUAL_REVERSE=true` only after
   the reverse ESC path is verified. Use the normal explicit Web ARM action
   only when ready for the powered bench test. This part is no longer disarmed.

   Enable the input deliberately. Request a small forward command. Check motor
   and steering direction. Check reverse only with the verified reverse setup.
   Release input. Check neutral and stopping. Check focus loss, lost input,
   lease/link loss, STOP and RC takeover if fitted. Require a new Enable after
   interruption. Disarm and confirm the observed heartbeat state. Stop on any
   unexpected direction, continued output, stale sensor or CA failure.
   Use [the manual bench runbook](../../docs/runbooks/UGV_MANUAL_AUTHORITY_CANDIDATE.md)
   for detailed acceptance behavior. Its old candidate hashes and forward-only
   limits are historical; use this kit's matched image and current capabilities.
   Mission and floor driving acceptance remain separate site tests.

9. Roll back if a step fails.

   Stop the test, establish physical stopping, then disarm. Stop only this kit's
   services. For dependency shutdown, stop Livox first and Edge separately.
   Restore backed-up files, owners and modes from the chosen `.bak-<timestamp>`
   set. Restore prior env, binary, units, drop-ins and enabled service state.
   Run `systemctl daemon-reload`. Restore the saved state directory only when
   appropriate; frame alignment needs fresh verification after restart.
   Remove only newly installed files identified in your install record if
   returning to a bare NUC. Preserve credentials and backups until reviewed.

   For PX4 rollback, use the saved firmware **and this vehicle's** full params,
   then repeat SHA, CRC, `ver all` and readback checks. If reverting firmware,
   restore its matched Edge and authority key too. Close GCS control during
   diagnosis with `ORGCS_EDGE_MAVLINK_CONTROL=off`; also disable NAV_AUTO and
   EV send if parameter/vision writes must stop. Restart Edge only while
   disarmed. This does not cancel an already running native PX4 mission.
   If withdrawing the robot, use the existing quarantine/revocation runbook
   and revoke its control lease. Never restore donor credentials or CA files
   over another robot. Leave the owner's CA stack unchanged.

Local verification results are recorded in [VERIFICATION.md](VERIFICATION.md).
Hardware and outdoor acceptance must be recorded for the new robot itself.
