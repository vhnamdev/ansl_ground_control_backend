# Multi-source manual control (Phase H)

**Owner correction (2026-11-26):** the Mission-gated prototype and RC-selected Manual descriptions below are historical and do not satisfy the required behavior. Web mode selection is independent of RC; Manual RC on blocks keyboard, RC off permits it. See [current authority contract](MANUAL_AUTHORITY.md). Correction source/tests do not constitute a firmware flash or field acceptance.

This phase adds browser keyboard/gamepad input to the existing remote control lease and setpoint API. It does not introduce another lease, another command protocol or a new Edge installation workflow. On-screen pointer buttons share the same input session. Physical RC is a separate on-site authority; browser selection must never override it.

## Browser workflow

1. Use a member account with owner/DRIVE access and control permissions. Select an enabled, connected robot declaring a valid VELOCITY_SETPOINT capability in BODY_FLU, take its control lease, and satisfy existing armed/mode/freshness/stream gates.
2. Enable keyboard input explicitly in the focus-scoped panel. Hold WASD for forward/back/turn; release stops sending. Space on the focused panel sends the existing network STOP and disables input; Escape disables input. Typing in fields does not drive. On-screen buttons explicitly select pointer input when held.
3. For a standard Gamepad API controller, press a controller button if the browser has not exposed it yet, then Detect gamepads, select a device and Enable gamepad control. Center the left stick and release LB before movement can start. Hold LB (standard button 4) and move the left stick. Up/down controls FLU forward/back, left/right controls positive/negative FLU yaw. Deadzone is 0.15, rescaled outside the deadzone. Output is capped at 0.25 m/s and 0.3 rad/s, or narrower announced limits. No arm, mode, mission or other command is mapped to gamepad buttons. Z/lateral motion is not mapped.
4. Release LB or center the stick to stop input. Disable, focus loss, hidden tab, device loss, invalid input, interrupted sampling, authority/capability/lease changes or RC takeover disable the source. Re-enable deliberately after interruption; a held stick/button/key never automatically resumes. Completing the gamepad neutral handshake is required again after re-enabling.

Keyboard, gamepad and pointer are mutually exclusive. Switching to a new source cancels the old send loop/pending request. Late keyup/pointerup events from another source do not cancel the selected source. Panels do not own or release the runtime lease merely because input stops.

## Freshness, dispatch and authority

Gamepad sampling runs every 50 ms. A single session sender runs at 100 ms intervals, takes the latest sampled vector, allows only one outstanding request and expires gamepad input after 250 ms without samples. A sampling gap of 250 ms also disables the source before it can refresh a held input. The shared sender disables any manual source after a 250 ms event-loop stall, including held keyboard/pointer input. Setpoints are never queued, replayed or retried. Request cancellation cannot retract a packet already delivered.

Before dispatch, the session rechecks current owner/DRIVE access, permissions/session validity, selected robot lease/operator, connected streams, telemetry age <2 s, enabled ONLINE registry state, arming/mode/estop/watchdog and unchanged capability/frame. RC operating MANUAL, reported LOCAL control source or stale RC data blocks remote velocity input. Losing a gate interrupts the source; restoration alone does not re-enable it. Renewal/terminal dispatch failure that clears the session lease also clears the UI lease, requiring explicit acquisition again. Missing RC declarations are not evidence of hardware acceptance.

Stopping input means stop sending; it is not proof that the vehicle has stopped. The existing Edge watchdog handles missing setpoints (nominally about 500 ms). Network STOP is not a physical emergency stop. State/ACK/observed application remain distinct.

## Edge RC guard correction — source only, NOT_DEPLOYED

The existing Edge `takesOver` rule checks Mission/AI but omits velocity commands. An isolated guard regression demonstrates that RC operating MANUAL currently accepts otherwise-valid velocity setpoints at -1, 0 and +1 m/s (test exit 1). Thus frontend gates alone do **not** establish RC precedence end to end.

The user explicitly authorized a narrow exception to the earlier Edge-safety restriction. A two-line addition now includes `CommandEnvelope_Velocity` in `takesOver`, so the existing RC precondition rejects it before lease/sequence processing. STOP remains allowed, rejected packets do not consume sequence, and valid remote velocity works again after RC releases authority. No PX4, Simulink, adapter or other Edge safety rule changed. The focused regression now exits 0. Source-only patch: `/tmp/ansl-h-edge-rc-velocity.patch`; tests: `backend/internal/edge/agent/guard_rc_velocity_test.go`.

This fix has **not** been installed on the running NUC or any Edge process. Source verification cannot certify RC precedence on the currently deployed vehicle. Deployment and physical RC/control validation remain separate authorized work.

## Integration limits

Gamepad UI appears only for a declared BODY_FLU velocity capability. The observed UGV201 MAVLink mission declaration does not include velocity setpoints, so this work does not enable driving that physical vehicle with a gamepad. The UI explains the missing capability. No NUC/PX4 changes or robot commands are made by adding the browser input feature.

Browser tests inject standard Gamepad API readings and use dedicated local HTTP control/telemetry fixtures; they do not use the live backend, NATS or robot data. Hardware controller mapping, actual RC override timing, network-loss field behavior and physical stopping distances still require separate acceptance. Generic ROS2 remains NOT_IMPLEMENTED.


## Mission V2 velocity candidate — 2026-11-25

The source now includes the opt-in `mission-v2-velocity` UGV profile for the existing nominal-input/CA pipeline, with typed forward-only and rolling-turn constraints. W+A/W+D steer while moving; A/D alone and reverse are suppressed. Nominal limits are 0.25 m/s, 0.3 rad/s and radius 0.86 m, independently enforced server/Edge-side. They do not certify actual CA output speed. This profile uses a 250 ms maximum input lifetime, capped by remaining absolute command and lease expiry; the generic 500 ms description above is not its timeout.

After any nominal use, the first trial requires observed disarm before native mission start/resume. Pending native commands in both MAVLink profiles are cancellable across AUTO writes/ACK waits. No firmware, CA settings, deployment or actual control commands were changed. The currently observed installed NUC remains `mission` without velocity. CA observation was INVALID, so physical testing prerequisites remain unmet. See the [activation/operator/rollback runbook](runbooks/UGV_VELOCITY_MV2.md) and [verification report](reports/2026-11-25-velocity-mv2.md).


**Activation update 2026-11-25:** Fleet/Control and NUC Edge now run the reviewed velocity release. Its typed directional capability and actual UI display are verified read-only. Earlier NOT_DEPLOYED/mission-only descriptions above are historical checkpoints. No motion validation was performed; CA remains INVALID. See [activation evidence](reports/2026-11-25-velocity-activation.md).
