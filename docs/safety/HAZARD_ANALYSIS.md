# Hazard analysis: PX4 UGV (Stage 8)

| | |
|---|---|
| **Scope** | UGV with Pixhawk + PX4 (rover airframe), connected to the GCS through the `orgcs-edge` agent and the `mavlink` adapter |
| **Current stage** | **8b-mission on ugv-201**: PX4 missions behind `ORGCS_EDGE_MAVLINK_CONTROL=mission`, Mission/AI chosen on the web, RC manual always wins |
| **Version** | First issued 2026-11-14, updated after every session ([§6](#6-test-log)) |
| **Person responsible for safety on site** | [fill in] |
| **Approver for stage changes** | [fill in] |

This document is required before any control of a real robot. It **complements** [`SAFETY_BOUNDARY.md`](../SAFETY_BOUNDARY.md) (the software invariants) and does not replace it. No control capability is enabled on a real robot without a signature in [§5](#5-stage-gates).

## 1. Vehicle and operating area

| Parameter | Value |
|---|---|
| Robot ID | `ugv-201` |
| Frame, mass | [fill in] |
| Hardware top speed / limit allowed in tests | [fill in] m/s / [fill in] m/s |
| Test area | [fill in: place, size, obstacles, people around] |
| Physical E-stop | [fill in: motor power cut-off switch, where it is on the vehicle] |
| RC kill switch | [fill in: RC channel, PX4 `RC_MAP_KILL_SW` / `MAN_KILL`] |
| RC loss failsafe (`NAV_RCL_ACT`, `COM_RC_LOSS_T`) | `NAV_RCL_ACT=2` (RTL) on ugv-201, seen outdoors on 2026-11-21. [fill in: `COM_RC_LOSS_T`] |
| GCS loss failsafe (`NAV_DLL_ACT`) | `NAV_DLL_ACT=0` on ugv-201. The companion heartbeat does not arm it, see H3 |
| Battery failsafe (`BAT_LOW_THR`, `BAT_CRIT_THR`, `COM_LOW_BAT_ACT`) | [fill in] |
| PX4 geofence (`GF_ACTION`, `GF_MAX_HOR_DIST`) | [fill in] |

## 2. Rating scale

- **Severity (S):** 1 negligible · 2 minor equipment damage · 3 vehicle or property damage · 4 injury.
- **Likelihood (L):** 1 very rare · 2 rare · 3 possible · 4 frequent.
- **Risk** = S × L. ≥ 8: do not operate. 4–6: operate only with verified mitigations. ≤ 3: acceptable.
- The **residual** column is the risk after the mitigations.

## 3. Hazards (stage 8a: telemetry only)

| ID | Hazard | Cause | S | L | Mitigation | Evidence | Residual |
|---|---|---|:-:|:-:|---|---|:-:|
| H1 | Unintended motion caused by the GCS | Software bug, operator mistake, compromised server | 4 | 2 | In telemetry-only mode the adapter declares no control capability, so the server refuses leases, the edge Guard refuses commands and the adapter refuses every `Execute`, `ApplySetpoint`, `StoreMission`. The only frame sent is the companion HEARTBEAT (H3) | `TestReadOnlyRefusesEveryControlPath`, `TestWireTransmissions` (on the wire: HEARTBEAT only), `TestOverUDP`. Drill 2026-11-14: `AcquireLease` → `failed_precondition`, STOP → `REJECTED NOT_SUPPORTED` | 4×1=4 |
| H2 | The operator believes STOP on the GCS stops the vehicle | STOP really does stop the simulated robots | 4 | 3 | In telemetry-only mode STOP returns `REJECTED` with reason "telemetry-only". **The safety pilot with the RC and kill switch is the only way to stop.** Briefing before every session | Drill: STOP refused with a reason. [FIRST_PX4_UGV](../runbooks/FIRST_PX4_UGV.md) step 0 | 4×1=4 |
| H3 | The GCS triggers a PX4 failsafe | PX4 arms its GCS-loss failsafe (`NAV_DLL_ACT`) only after seeing a GCS heartbeat; an observer that sends one and then crashes would make PX4 RTL or Hold | 3 | 2 | **Never send a GCS heartbeat.** On the Pixhawk USB port PX4 only starts MAVLink after receiving MAVLink, so the adapter sends a 1 Hz HEARTBEAT as an onboard computer (`MAV_TYPE_ONBOARD_CONTROLLER`, `MAV_AUTOPILOT_INVALID`, component 191), which does not count as a GCS for link-loss failsafes. `auto` mode enables it only on the autopilot's USB port; radio, UDP and TCP send nothing. No stream requests | `TestWireTransmissions`, `TestHeartbeatAuto`, `TestNodeConfig`. Measured on the vehicle 2026-11-20: listening only gives 0 frames, with the heartbeat ~375 frames/s | 3×1=3 |
| H3b | The agent stops or crashes and PX4 loses the companion heartbeat | Service restart, NUC hang | 2 | 2 | PX4 has no failsafe on the companion heartbeat outside OFFBOARD, and the adapter never uses OFFBOARD | 2026-11-20: agent stopped for 15 s with PX4 in HOLD, disarmed: mode stayed HOLD, no failsafe event. Not tried while armed or during a mission | 2×1=2 |
| H4 | Old data shown as live | Unplugged cable, hung PX4, flaky radio link | 3 | 3 | After 3 s without heartbeat the adapter stops publishing state and the server marks it `STALE` on its own clock. Positions older than 2 s or without a 3D fix get `position_valid=false`. `autopilot.link_lost` / `link_restored` events | `TestEventsModeArmLinkLoss`, `TestPositionInvalidWithoutFixOrWhenStale`. Drill: FRESH → STALE → FRESH on unplug/replug | 3×1=3 |
| H5 | Wrong position or heading shown | Frame convention mix-up (NED/FRD ↔ ENU/FLU), wrong units (1e7, cm/s, cdeg) | 3 | 2 | Conversions live in `urp/frames.go` with golden tests, plus full conversion tests in the adapter | `TestTelemetryConversion`. **Still to do:** compare with QGroundControl on the real vehicle (FIRST_PX4_UGV step 6) | 3×2=6 → verify on test day |
| H6 | Telemetry of another vehicle shown | Several system ids on one link (shared radio, mavlink-router) | 3 | 2 | The adapter locks onto the first autopilot it sees (component 1) and ignores GCSs, companions, gimbals. `--mavlink-sysid` pins it. `autopilot.vehicle_mismatch` warning when the airframe is not a rover | `TestNoStateUntilAutopilotSeen`, `TestVehicleMismatchWarns`, `TestTelemetryConversion` (sysid 2 ignored) | 3×1=3 |
| H7 | Robot impersonation or leaked credentials | Copied seed file, weak password, a deleted former owner keeping the seed | 3 | 2 | One nkey per robot, the server stores only the public key. Fleet's auth callout issues JWTs (1-hour expiry) only to owned, enabled robots. `RevokeRobotKey`, quarantine or deleting the owner kicks the connection at once through the system account; deleting the owner also deletes the key. Per-robot NATS ACLs. Seed chmod 600, gitignored | `TestRobotKeyLifecycle`, `TestDeletedMemberRobotIsDisconnected`: connection dropped in < 5 s, reconnect gets `authorization violation`. If a kick fails: 1 hour at most (JWT expiry) | 3×1=3 |
| H8 | The edge runs the simulator under a real vehicle's ID | Missing or broken configuration | 3 | 2 | `orgcs-edge run` requires `--adapter`; there is no `sim` default any more. Simulator identities carry the `simulated` flag and the UI shows a SIM tag | Drill: a broken env file used to start the simulator. Fixed: a missing adapter is `fatal` | 3×1=3 |
| H9 | Wrong battery reading leads to overuse | No battery monitor configured on PX4 | 2 | 3 | Without data `Availability` ≠ AVAILABLE (the UI never shows a fake 0 %). PX4's battery failsafe is the primary protection | `TestPositionInvalidWithoutFixOrWhenStale` (battery without data) | 2×2=4 |
| H10 | Telemetry lost because QGroundControl or another bridge fights for the serial port | Two programs opening `/dev/ttyACM0` | 1 | 3 | One program per port. If another bridge needs the USB port, put `mavlink-router` in front and fan out over UDP (runbook §7), with the vehicle owner's approval | Runbook | 1×3=3 |
| H11 | USB cable yanked while driving | Testing while moving | 2 | 3 | First sessions with **wheels off the ground** or parked and disarmed. Tidy wiring. In telemetry-only mode a lost link only affects the GCS | Checklist | 2×1=2 |
| H12 | Vehicle runs away during a session (independent of the GCS) | PX4 configuration, RC loss | 4 | 2 | PX4 RC failsafe, kill switch, fenced or empty test area, wheels up in the first session | Checklist step 0. [fill in: RC failsafe check before the session] | 4×1=4 |
| H13 | The Pixhawk goes silent on USB | Pixhawk USB stack stuck (seen 2026-11-21) | 2 | 2 | The adapter reopens the port after 8 s without frames and the robot shows STALE/OFFLINE. Unplugging and replugging the USB cable recovers it; a battery power cycle may not, since USB keeps the Pixhawk powered | Seen outdoors 2026-11-21, recovered by replugging | 2×1=2 |

## 4. Extra hazards when control is enabled (8b)

To be analyzed and verified first on PX4 SITL, then with wheels up, then on the ground:

| ID | Hazard | Requirement before enabling |
|---|---|---|
| C1 | Setpoints stop but the vehicle keeps moving | `Hold()` must move PX4 to `AUTO.LOITER` with `MAV_CMD_DO_SET_MODE` and wait for the HEARTBEAT to confirm, not just stop an OFFBOARD stream. SITL tests for watchdog, network loss, agent crash |
| C2 | PX4 leaves OFFBOARD when the stream stops (`COM_OF_LOSS_T`) | Document `COM_OBL_RC_ACT`. Set `COM_OF_LOSS_T` ≤ the watchdog |
| C3 | Wrong velocity frame (BODY_NED vs FLU) | Golden tests against real PX4 logs. Wheels-up test |
| C4 | STOP must really stop | STOP maps to PX4 Hold plus mode confirmation. Measure the delay from click to wheels stopped |
| C5 | Commands while the RC overrides | The adapter refuses them while the RC pilot drives |
| C6 | Robot clock skew | NTP/chrony on the edge machine. Skew > 2 s refuses every command (fail-safe) |
| C7 | Leaving the area | PX4 geofence enabled together with the GCS mission geofence |
| C8 | Credentials | nkeys + auth callout (SECURITY.md) |

### 4.1 PX4 missions (8b-mission, implemented, OFF by default)

Enabled only with `ORGCS_EDGE_MAVLINK_CONTROL=mission`. With `off` the adapter writes nothing but the companion heartbeat (`TestControlOffDeclaresNothingAndWritesNothing`). Even when enabled: **no arming, no velocity setpoints**. What may be sent to PX4: the mission protocol, `DO_SET_MODE` to `AUTO.MISSION`, `AUTO.LOITER` or `MANUAL` (RC takeover only), `MISSION_START`, and `PARAM_SET` for the listed tuning parameters while disarmed.

| ID | Hazard | Mitigation | Tests |
|---|---|---|---|
| C-M1 | Running the wrong mission (old, another robot's, tampered) | After upload the whole mission is read back from PX4 and compared item by item; the checksum is returned only if it matches. `MISSION_START` must carry the mission id, version and checksum stored on PX4. Request ids prevent duplicate uploads and commands. One owner per robot; commands go to exactly `robot.<id>`. Uploads are refused while PX4 is armed in AUTO | `TestMissionRoundTrip`, `TestIssueCommandIsIdempotent`, `TestUploadIsIdempotent`, `TestUploadRefusedWhileDrivingItself` |
| C-M2 | Upload interrupted (link loss, PX4 error, no answer) | Any error fails the upload and clears the stored checksum, so a later start is refused ("no mission stored"). 1.5 s timeout per item, ≤ 10 s overall | `TestUploadInterruptedLeavesNoFalseChecksum` (error at item 2; silence after item 1) |
| C-M3 | The RC manual position must beat every remote command | RC channel rule (`ORGCS_EDGE_RC_MANUAL`, ugv-201: `ch7>1700&&ch8<1300`). When it matches: OperatingMode = MANUAL, the edge refuses Mission/AI and MISSION_START/RESUME ("RC manual mode is active"), and flipping to manual during a mission hands PX4 back to MANUAL. Hold/STOP/Pause **never** change the mode while the RC drives or PX4 is not in AUTO. RC older than 1 s is stale and never reports MANUAL. MANUAL cannot be chosen from the web | `TestRCManualMode`, `TestRCStaleIsNotManual`, `TestRCManualTakesPX4OutOfAuto`, `TestAgentRefusesMissionWhileManual`, `TestMissionRefusedWhenManualOrDisarmed`, `TestOperatingModeFlow` |
| C-M4 | GCS, network or edge dies during a mission | PX4 **keeps running** the loaded mission (that is how PX4 works). Stop it with the RC (manual or kill switch). Lease loss or the watchdog makes the edge switch to `AUTO.LOITER` if the edge is alive. The companion heartbeat does **not** arm PX4's GCS-loss failsafe (`NAV_DLL_ACT`). RC loss triggers `NAV_RCL_ACT` (RTL on ugv-201). A safety pilot holds the RC the whole time | Wheels-up drill (§5). [fill in: decide RC-loss and data-link-loss actions before long-range runs] |
| C-M5 | Mode change while the vehicle moves | `SET_OPERATING_MODE` needs a lease + `confirmed`. Choosing IDLE or AI during a mission → `AUTO.LOITER` (stops in place), HEARTBEAT confirmation within 2 s or FAILED | `TestOperatingModeFlow`, `TestWebSelectsAIModeAndStopsMission`, `TestMissionRoundTrip` (pause/resume) |
| C-M6 | Two people in control | Exclusive lease per robot. Only the owner and members with a DRIVE share can take it; losing access revokes it. The admin cannot drive | `TestOwnership`, stress `lease` (20 people competing for one robot: exactly 1), `isolation` |
| C-M7 | A tuning change makes the vehicle faster or twitchier than expected | Only listed parameters (speed setpoint, turn gain), only within fixed ranges, only while disarmed (checked by the Guard and again by the adapter), confirmation dialog, PX4 echo required, `parameter.changed` event | `TestTuningParameters`, `TestGuardSetParameterOnlyWhileDisarmed`, `TestSetParameterPolicy` |

## 5. Stage gates

| Transition | Conditions | Signature |
|---|---|---|
| → 8a (telemetry only) on the real vehicle | No item ≥ 8 left in §3. §1 filled in. Safety pilot briefed | [fill in] |
| 8a → 8b (real STOP/Hold) | C1, C4, C5 met. SITL tests pass. Independent review (CONTRIBUTING) | [fill in] |
| 8b → teleop | C2, C3, C6, C7 met. Wheels-up, then fenced-area tests. Written operating approval | [fill in] |
| → autonomous missions (8b-mission) | Implemented: §4.1 C-M1…C-M7, SITL (fake-px4) passing. On the real vehicle, the §5.1 checklist **ticked and signed by the operator on site** | [fill in] |

### 5.1 Enabling missions on the real vehicle (ticked by the operator on site only)

In order. If a step fails, stop and set `ORGCS_EDGE_MAVLINK_CONTROL=off` again.

- [x] Wheels off the ground. Kill switch and RC tried: the vehicle stops at once. (2026-11-21)
- [x] RC manual rule measured on this vehicle: three-position selector on CH7/CH8 (manual: CH7 ≈ 2005 µs, CH8 ≈ 982 µs; mission: CH7 ≈ 982, CH8 ≈ 2005; third position: both ≈ 982). `ORGCS_EDGE_RC_MANUAL='ch7>1700&&ch8<1300'`. The GCS mode bar follows the switch within 1 s. (2026-11-21)
- [ ] Upload a mission from the GCS, then download it in QGroundControl (Plan → Download): same number of points, same coordinates, same order.
- [~] Wheels up: Start → wheels turn in AUTO.MISSION. Pause → stop (LOITER). RC to manual halfway → the RC drives at once, the GCS shows MANUAL, Start/Resume refused. (Indoors PX4 refused AUTO without GPS; the takeover part was verified outdoors.)
- [ ] GCS/network off during a run (wheels up): record what PX4 does (expected: keeps going). Stop with the RC.
- [~] On the ground in an open area, someone holding the RC, short mission (≤ 3 points, ≤ 20 m), speed ≤ 1 m/s. (First run 2026-11-21, see §6.)

## 6. Test log

| Date | Stage | Result | Findings / actions |
|---|---|---|---|
| 2026-11-14 | Hardware-free drill (`fake-px4`) | Pass | An env file broken by a name with parentheses made the agent run the simulator (fixed, H8). Link loss still reported FRESH (fixed, H4) |
| 2026-11-15 | 8a on the real vehicle, indoors, wheels up (Pixhawk 6X, PX4 rover, SiK radio on TELEM1 → NUC, agent on the NUC over Wi-Fi) | T1–T6 pass. T7–T10 not done (needs outdoors with GPS) | The Pixhawk USB port sends no MAVLink to a pure listener (no `SYS_USB_AUTO` in this firmware), so TELEM1 was used. On the first radio unplug/replug the agent reopened the port but received nothing (1 in 3 tries); added a serial reopen after 8 s without frames. Battery: PX4 sends no readings (no battery monitor configured). After the GCS rebooted NATS did not come back: `docker kill -s HUP` in the enroll script marked the container as manually stopped (fixed, reload with `exec`). Edge installed as a systemd service on the NUC |
| 2026-11-20 | 8a: Pixhawk ↔ NUC moved to **USB** (`usb-Auterion_PX4_FMU_v6X.x_0-if00`) instead of the radio | Pass indoors | Measured on hardware: listening only gives 0 frames, with the companion HEARTBEAT ~375 frames/s. Companion heartbeat mode added (H3, H3b). Telemetry FRESH on the GCS: mode HOLD, heading 76°, attitude, GPS invalid (indoors). The agent uses ~2 % of one core and 19 MB RAM. NATS with nkey + TLS |
| 2026-11-20 | 8b-mission SITL: `fake-px4` + edge `--mavlink-control mission` on the dev stack, robot `px4-sitl` (key through auth callout) | Pass | Start while IDLE refused ("select Mission mode first"). Upload ACKNOWLEDGED (read-back matches). Start → AUTO, items 0→1→2→3/4, COMPLETED, upload COMPLETED. Unit: a failed upload leaves no checksum, RC manual blocks start, Hold never touches the RC |
| 2026-11-21 | 8b-mission on ugv-201 in the lab, wheels up | Partial | RC selector measured (§5.1). Manual/mission/AI positions reported within 1 s; flipping to manual during AUTO handed PX4 back to MANUAL. Indoors PX4 refused AUTO (no GPS) |
| 2026-11-21 | 8b-mission outdoors, phone 4G + Tailscale | First mission run | GPS weak near buildings (3–6 satellites); 8 satellites after moving the phone hotspot away from the GPS antenna. A 9 m straight route uploaded from the GCS and started with the RC: PX4 entered AUTO, reached waypoint 1, and the RC manual position took the vehicle back at once both times. 4G stayed FRESH (≈ 70 ms). Pixhawk went silent on USB once (H13). With the RC out of range PX4 entered RTL while armed (`NAV_RCL_ACT=2`). Position drift of 2–3 m with 7–8 satellites: wait for a better fix before judging route following |
| [fill in] | 8a outdoors: T7–T10 | | |
