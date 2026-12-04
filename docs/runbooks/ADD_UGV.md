# Add another PX4 UGV

Use this checklist for a second real vehicle such as `ugv-202`. It assumes the approved FMUv6X `manual-v2` firmware/Edge contract used by the first UGV. It is not permission to flash or move a vehicle. Keep the UGV disarmed and physically unable to move until the site operator approves movement; network STOP is not a physical E-stop.

## 1. Prepare and back up

1. Confirm the NUC has supported Linux, `systemd`, time synchronization, outbound access to the GCS NATS TLS address, and a stable PX4 serial-by-id path. The service user must be in `dialout`. Stop QGroundControl or any other process owning that serial port, or use `mavlink-router` to fan it out.
2. For LiDAR, install the vehicle's ROS 2 Humble driver plus Python 3, NumPy, `rclpy`, `sensor_msgs` and `sensor_msgs_py`. Confirm its `PointCloud2` topic and `ROS_DOMAIN_ID`. A camera is optional; leave camera variables unset on a camera-less UGV.
3. Identify the Pixhawk, NUC, vehicle, installed firmware and authoritative recovery image. Export all PX4 parameters with the normal QGroundControl procedure. Back up the NUC's `/etc/orgcs/edge.env`, Edge binary and systemd units privately. Hash the parameter export, recovery image, candidate firmware and binaries with `sha256sum`; record hashes without recording secrets.
4. Confirm local RC/kill authority, normal PX4 recovery, CA/LiDAR health, clock synchronization, and a stationary safe setup. Do not change arming, estimator, RC, PWM, gain or failsafe parameters to make acceptance pass.

## 2. Flash the approved firmware

1. Obtain the approved firmware artifact and its recorded SHA-256 from the private release manifest. The firmware must contain the receiver matching the protected manual-authority key; host tests alone are not a flash candidate.
2. Verify the artifact hash before copying and again on the flashing host. Flash it with the site's supported PX4/QGroundControl procedure for the exact board target.
3. Require the flasher to finish its erase/program/verify phase successfully. Record the tool's reported image CRC/checksum and compare it with the value produced for the same approved artifact; do not accept a skipped or failed verify. Reboot, reconnect, identify the running firmware, and export parameters again. Compare against the backup and investigate every unexpected change.
4. Keep control disabled until the matching Edge profile, backend contract and NATS permissions are ready. Never run `manual-v2` against legacy firmware.

## 3. Register the robot and issue its robot key

Choose a unique immutable ID matching `^[a-z0-9][a-z0-9-]{1,62}$`; it must not collide with a simulated robot. Run enrollment as the member who will own the UGV, using an already exported `ORGCS_TOKEN` rather than putting credentials on the command line:

```bash
scripts/enroll-robot.sh ugv-202 \
  --vehicle ugv --name "UGV 202 (PX4)" --site lab-a \
  --model px4-rover --tags px4 \
  --nats-url 'tls://<GCS-address>:4222' \
  --mavlink 'serial:///dev/serial/by-id/<PX4-device>'
```

Enrollment registers the robot, makes that member its owner, generates a NATS nkey, sends only the public key to Fleet, and writes a mode-600 bundle under `deploy/robots/`. Install the generated environment, nkey seed and CA at the paths printed by the script, then remove the staging copy of the seed. Never print, paste, commit or reuse a robot seed.

## 4. Install Edge and LiDAR

Build the x86-64 Edge binary from the approved revision. On the NUC, install it at `/usr/local/bin/orgcs-edge`, install [`deploy/edge/orgcs-edge.service`](../../deploy/edge/orgcs-edge.service), and change `User=` only if the actual service account is different. Install the manual-authority key from the private approved bundle as a service-user-owned `0600` file. The key must match the flashed firmware; never display or copy it into this runbook.

Preserve the enrollment-generated NATS settings and add the vehicle-specific settings below to `/etc/orgcs/edge.env`:

```bash
ORGCS_EDGE_ROBOT_ID='ugv-202'
ORGCS_EDGE_DISPLAY_NAME='UGV 202 (PX4)'
ORGCS_EDGE_VEHICLE='ugv'
ORGCS_EDGE_ADAPTER='mavlink'
ORGCS_EDGE_MAVLINK_ENDPOINT='serial:///dev/serial/by-id/<PX4-device>'
ORGCS_EDGE_MAVLINK_HEARTBEAT='auto'
ORGCS_EDGE_MAVLINK_CONTROL='manual-v2'
ORGCS_EDGE_MANUAL_KEY_FILE='/etc/orgcs/manual-authority.key'
ORGCS_EDGE_LIDAR_UDP='127.0.0.1:47800'
ORGCS_NATS_URL='tls://<GCS-address>:4222'
ORGCS_NATS_NKEY_FILE='/etc/orgcs/ugv-202.nk'
ORGCS_NATS_CA_FILE='/etc/orgcs/nats-ca.pem'
```

Do not set legacy `ORGCS_EDGE_RC_MANUAL`, `ORGCS_EDGE_RC_MISSION` or `ORGCS_EDGE_RC_AI` to select web product modes in the `manual-v2` profile. For this camera-less vehicle, leave `ORGCS_EDGE_CAMERAS` and `ORGCS_EDGE_CAMERA_CMD` unset.

Install `deploy/edge/orgcs-lidar-bridge.py` at `/usr/local/bin/orgcs-lidar-bridge.py` and [`deploy/edge/orgcs-lidar-bridge.service`](../../deploy/edge/orgcs-lidar-bridge.service). Its defaults read `/livox/lidar` and send to `127.0.0.1:47800`; if the vehicle differs, set `ORGCS_LIDAR_TOPIC`, `ORGCS_LIDAR_UDP_TARGET` and `ROS_DOMAIN_ID` in a protected environment file referenced by the unit. The bridge target must equal `ORGCS_EDGE_LIDAR_UDP`. Run the bridge `--self-test`, then enable both services:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now orgcs-lidar-bridge orgcs-edge
sudo systemctl status orgcs-lidar-bridge orgcs-edge
```

## 5. Verify before movement

- Logs identify only `ugv-202`, the intended PX4 system, `manual-v2`, the expected serial path, TLS NATS, and the LiDAR UDP listener. There are no authorization, key-pairing, serial-owner or PointCloud errors.
- `FleetService.GetRobot` and the web show `ugv-202` ONLINE with the expected identity/capabilities. The NATS connection is `orgcs-edge/ugv-202`; no data appears under `ugv-201`.
- Both UGVs remain visible simultaneously. Create distinct routes, upload each to its own robot, and confirm the map uses a different robot color for each. Confirm the second robot exposes no camera.
- With propulsion inhibited, verify fresh typed RC OFF/ON/unknown evidence, a nonzero receiver epoch, native modes, neutral outputs, LiDAR/CA health and normal PX4 preflight status. Unknown or stale RC evidence must fail closed.
- Acquire/release each robot's lease independently as the intended operator. Selecting or enabling Manual must not arm or move it. Verify normal confirmed ARM/DISARM only in the separately approved safe setup, then perform the movement/stop checks in `UGV_MANUAL_AUTHORITY_CANDIDATE.md` with local physical authority.

## 6. Roll back

Stop the test, disarm, establish local physical authority, and keep the vehicle stationary. Disable only the new UGV's Edge and LiDAR services. Restore its privately backed-up complete Edge binary, environment and units; restore the approved firmware baseline and its saved parameters using the normal recovery procedure, then repeat hash/CRC verification and read-only health checks. If only remote control must be closed while diagnosis continues, set `ORGCS_EDGE_MAVLINK_CONTROL='off'` and restart Edge; this does not erase a mission already stored on PX4.

If the robot must no longer connect, quarantine/revoke it with `scripts/revoke-robot.sh ugv-202 "<reason>"`; separately revoke any active control lease. Record restored hashes, firmware identity, parameters, neutral/RC evidence and unrelated-service status. Do not delete backups until rollback has been reviewed.
