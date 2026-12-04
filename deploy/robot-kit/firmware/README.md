# Firmware

Use the lab FMUv6X image with SHA-256 prefix **`87e046b0`**. It is PX4
**1.14.3 + the custom Simulink UGV application + the EKF2 global-origin fix**.
The build target is `px4_fmu-v6x_multicopter`, with the custom rover airframe
`50005_cnu_arkerman_ugv`. A stock multicopter or rover image is not equivalent.
Do not add the binary or the manual-authority key to this repository.

The built image is recorded on the NUCs at:

```text
~/ansl-ugv2-20261127/fw-origin-20261201.px4
```

The builder is the owner's laptop WSL tree:

```text
~/ansl-manual-build-20261126/px4-target
```

The EKF2 patch is in `ekf_helper.cpp`. The status record names the source backup
`ekf_helper.cpp.bak-origin-20261201`. PX4 1.14.3 otherwise fails to establish the
global origin from the no-GPS external-vision path. Keep the patched source,
generated Simulink app, build manifest and matching authority key together.
The app's fixed origin must match `ORGCS_EDGE_EV_ORIGIN` exactly. Recover its
numeric value from the private reference or authoritative firmware record.

PROJECT_STATUS records a 2026-12-01 flash and CRC verification on both UGVs.
Its later note questions whether the first UGV still has an older image.
These snapshots contain no fresh runtime firmware verification. Treat this as
the **intended artifact**, not a new claim that both installed images match.

1. Obtain the image and the trusted **full 64-digit SHA-256** from the lab owner.
   Only the prefix is supplied in this kit. A prefix alone is not an integrity
   check. Obtain a known-good recovery image and the robot's full parameter
   backup too. Confirm the manual-authority key matches this build.
2. Check `sha256sum "$IMAGE"` before transfer and again on the flashing NUC.
   Compare the full digest with the manifest. Record it privately. Check the
   image's board target. Do not flash a different board or an older candidate.
3. Confirm stationary and **disarmed** as a separate step. Inhibit propulsion.
   Stop `orgcs-edge`. Close QGC and any other USB reader. Use `fuser` or `lsof`
   on the actual Pixhawk port and require it to be free. Do not use the CA UART.
4. Use the lab's recovered `flash_generic.py` from the matching build tools.
   The snapshots do not include that tool or its exact invocation. Check its
   help first. A port-based invocation normally has this form; confirm the
   options against the recovered tool before running it:

   ```bash
   IMAGE="$HOME/ansl-ugv2-20261127/fw-origin-20261201.px4"
   FLASH_TOOL='<path-to-recovered-flash_generic.py>'
   PX4_PORT='/dev/serial/by-id/<PX4-device>'
   sha256sum "$IMAGE"
   sudo systemctl stop orgcs-edge
   sudo fuser "$PX4_PORT"
   python3 "$FLASH_TOOL" --help
   python3 "$FLASH_TOOL" --port "$PX4_PORT" "$IMAGE"
   ```

   A no-owner `fuser` result is expected. Any listed PID blocks flashing.
   Follow the tool's USB replug/bootloader prompt with stable power. Require
   erase, program and CRC verification to finish successfully. Keep the
   artifact SHA and reported CRC in the private install record. Do not infer
   a flash CRC from the `.px4` container SHA; they measure different data.
5. Reboot. With Edge still stopped, use QGC's MAVLink console and run `ver all`.
   Record PX4 version, board and source/build identifiers. Compare them with
   the trusted build record. `ver all` alone does not prove a Simulink patch
   or the origin fix. Require the matched artifact and successful CRC too.
6. Export parameters again. Investigate unexpected changes. Load the common
   baseline and do per-vehicle calibration in the main guide. Confirm
   `SYS_AUTOSTART=50005`, `SYS_AUTOCONFIG=0` and rover `MAV_TYPE=10` after reboot.
   Close QGC before Edge uses USB again. Verify the matching manual-v2 receiver
   handshake and indoor origin behavior during the later disarmed checks.

For recovery, stop and disarm first. Free the USB owner again. Flash the
robot's known-good recovery artifact with the same SHA/CRC procedure. Restore
that robot's saved parameters. Verify `ver all` and parameter readback before
restoring its matching Edge/key bundle. Never restore another vehicle's full
parameter dump. Do not force arming or change failsafes to hide a mismatch.
