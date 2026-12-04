**2026-11-26 candidate update:** authenticated session/epoch/grant interfaces, normal Web ARM/DISARM and the full FMUv6X candidate are now built and verified offline. [Current evidence](reports/2026-11-26-manual-authority-candidate.md) supersedes the historical target-unavailable statements below. Native MANUAL is the corrected driving mode; HOLD does not accept manual velocity. A signed neutral controller source satisfies the normal PX4 manual-input interface without granting motion. Physical RC evidence is separate. No correction is installed/flashed or field-accepted.

# Web-selected modes and exclusive manual input

Owner specification, 2026-11-26. This supersedes the earlier Mission-gated keyboard prototype. Mode selection and manual input authority are separate concepts.

## Required behavior

| Web-selected mode | RC link | Keyboard/gamepad/pointer | Meaning |
|---|---|---|---|
| MANUAL | ON | Blocked | Physical RC has exclusive manual authority. |
| MANUAL | OFF, explicitly reported and fresh | Allowed under the normal lease/state contract | Operator drives using the selected web input. |
| MANUAL | Unknown/stale | Blocked | Missing evidence must not be interpreted as RC off. |
| MISSION | Any | Blocked | Autonomous waypoint execution starts only by an explicit mission-start action. |
| AI | Any | Blocked | Separate AI mode; selecting it does not implement an AI executor. |

The web can select MANUAL, MISSION or AI with RC on, off or not yet observed. Existing account permissions, lease ownership and command confirmation remain; **there is no RC-power/channel prerequisite to choosing a mode**. Mode selection never arms the vehicle.

Selecting MANUAL in the new adapter explicitly prepares PX4 MANUAL. The application mode and PX4 mode remain separately reported. Selecting Mission does not start a mission or automatically set AUTO.MISSION; Start/Resume is a separate command. Switching away from active autonomy first cancels/stops it. Keyboard input never travels under the Mission operating mode.

## Contracts and compatibility

- `CapabilitySet.operating_mode_policy = WEB_RC_EXCLUSIVE` declares this behavior. Old/unknown policy declarations do not enable corrected manual input in the frontend.
- `ModeState.operating_mode` reports the web selection; RC channel positions no longer override it for the new profile.
- `RcState.link_state` reports UNKNOWN/OFF/ON, with separate freshness/age. `RC_CHANNELS.present` and centered channel values are not transmitter-link proof.
- Mode commands use existing `IssueCommand.setOperatingMode`; no parallel command API is introduced.
- The new Edge profile is `ORGCS_EDGE_MAVLINK_CONTROL=manual-v2`, UGV only, with no required RC Manual/Mission selector rules. Old selector-based profiles remain legacy compatibility paths and do not satisfy this corrected flow.
- The firmware emits `ANSL_RC` from local physical-receiver/watchdog evidence. OFF represents loss/unavailability of the receiver link; a transmitter's physical power cannot be measured remotely if it is unpaired or unobservable.

Unknown policy values cannot fall back to legacy velocity permission. Older firmware does not emit the explicit RC evidence and rejects the new manual input array; it must not be declared compatible merely because it sends normal RC_CHANNELS.

## Independent enforcement

**Frontend:** the three mode buttons do not use RC power as their enable condition. Manual input requires selected MANUAL, fresh explicit RC OFF, drive permission, a live owned lease, fresh connected state, supported velocity geometry and normal armed/mode/estop checks. Native PX4 MANUAL alone is not evidence of RC authority. RC ON interrupts input; turning RC off does not replay held keys or a gamepad stick. The user deliberately enables an input again.

**Backend:** Control reads a bounded in-memory telemetry view, validates subject/header identity, rejects stale/reordered proof and checks current mode/RC before publishing setpoints for the new policy. No database query is added to every input tick. A NATS read permission for `robot.*.telemetry.state` is added to the Control service's source configuration and generator; a future rollout must apply it.

**Edge:** Guard independently checks mode and RC evidence. The adapter repeats the check before accepting/sending manual frames. Mode transitions invalidate previous manual input/watchdog ownership, including in-flight validated samples. An obsolete watchdog/HOLD cannot cancel a newer native mission. Normal input release sends one bounded zero request; it ends manual watchdog ownership without being reported as a network-loss fault. Unexpected input/link loss still invokes the local watchdog.

**Firmware source:** manual input uses array `0x4d41`, name MANV2, source byte 1. It is distinct from legacy Mission input. Local RC ON or unknown/stale evidence prevents manual takeover and preempts ownership. Receiver deadlines, sequence/takeover IDs, terminal STOP and mode/arming/other-owner gates apply before the existing downstream CA. Packet duplication/reordering cannot renew stale motion or undo a terminal stop. A deliberate later input uses a newer takeover ID.

Physical RC, local kill and local safety remain independent of the browser. Neither zero requests nor ACKs establish physical stopping. The first-trial remote axis/forward/turn limits are preserved; they do not certify the speed produced by downstream CA.

## Source files and verification boundaries

- Proto: `proto/orgcs/urp/v1/{identity,state}.proto` and generated clients.
- Shared/backend policy: `backend/internal/urp/manual_authority.go`, Control `manual_state.go`, Guard/Agent and command policy.
- Edge: `backend/internal/edge/adapters/mavlink/manual_v2.go` plus the shared transport/lifecycle.
- Frontend: `src/lib/manual-authority.ts`, mode bar, teleop session/panel and Korean strings.
- Firmware source and reproducible offline checks: [firmware/manual_v2](../firmware/manual_v2/README.md).

The actual original uploaded SLX is preserved. No MATLAB/Simulink installation or full current generated-controller build is available in this workspace. Host receiver tests, uORB-double glue tests and a compiled integration fixture establish only their stated source behavior. They do **not** establish complete target firmware integration, normal PX4 no-GPS arming, physical RC routing, actual CA output, stopping or mission execution.

See the [correction report](reports/2026-11-26-manual-authority-correction.md) for actual checks and exit codes. No correction firmware was flashed, no corrected backend/Edge binaries were deployed and no real command was sent during source work. Deployment of the earlier Mission-gated prototype is historical and is not acceptance of this requirement.

## Remaining activation work

1. Obtain the authoritative full generated-controller/PX4 source and toolchain, integrate the module and build the complete firmware. Review that artifact and its control paths.
2. Confirm deployment permission; do not flash from a host-test result. Coordinate firmware, new Edge profile, backend/NATS permission and telemetry consumers. Verify typed RC proof through the actual API/streams before movement.
3. With a separately approved on-site procedure, check Manual RC on/off exclusivity and stopping, then Mission/AI separation and the normal local safety/CA/position prerequisites.

Do not bypass RC, estimator, arming or failsafe checks to conceal an incomplete integration.
