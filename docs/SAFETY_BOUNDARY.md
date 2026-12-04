# Control safety boundary

> Current scope: the simulator, and the real PX4 UGV `ugv-201`, which runs PX4 missions only behind `ORGCS_EDGE_MAVLINK_CONTROL=mission`, with the RC transmitter always able to take over. Real actuators are only commanded after the gates in [`safety/HAZARD_ANALYSIS.md`](safety/HAZARD_ANALYSIS.md) §5 and an operating approval for each robot.
>
> STOP on the web is a **software command over the network**. It **does not replace** a physical E-stop or an operator on site.

## 1. Invariants and where they are enforced

| # | Invariant | Server (control) | Edge (agent) | Evidence |
|---|---|---|---|---|
| I1 | At most one live lease per robot | PK `active_leases(robot_id)` + conditional upsert | The Guard keeps one lease; a superseding lease reports "lost" and HOLDs | `TestEndToEnd/lease_is_exclusive`, `TestGuardLeaseRevokeAndSupersede` |
| I2 | Commands without a lease are refused (except STOP) | `nextSequence` checks lease, operator, expiry | `NO_LEASE`, `LEASE_MISMATCH` | `TestGuardRejections`, e2e `forged commands` |
| I3 | Expired commands are never executed | Setpoint TTL 300 ms, commands 3 s | `expires_at`, skew ≤ 2 s, lease timed on a monotonic clock | `TestGuardRejections/expired*`, e2e `stale` |
| I4 | No replay or reordering | Sequence incremented atomically per lease | `seq > last`; refused commands do not consume a sequence | `TestGuardRejectsReplayAndReorder`, e2e `replay` |
| I5 | Losing setpoints stops the robot | — | 50 Hz watchdog, deadline = min(ttl, `setpoint_timeout_ms`) → `Hold()` | e2e `teleop and watchdog`, simulator unit tests |
| I6 | Ending the lease stops the robot | REVOKE broadcast on release/revoke/expiry | `failSafe` when the lease is lost or expires | e2e `lease release` |
| I7 | Out-of-range values are refused, never clamped | `checkSetpoint` | `checkVelocity` | `TestCheckSetpoint`, `TestGuardRejections/out_of_bounds` |
| I8 | The admin cannot bypass safety | The admin has no `control.lease/command` | The edge ignores roles | `TestRoleMatrix` |
| I9 | "Sent" is not "executed" | `SENT → ACCEPTED → APPLIED` | The adapter returns `Accepted` or `Applied` | `TestStatusFromAck` |
| I10 | Losing the server never leaves a robot running an old command | — | The watchdog uses only the local clock. No reconnect buffer | design + I5 |
| I11 | Setpoints never go through JetStream | Only `nc.Publish` (Core) | — | ADR-004, code review |
| I12 | The RC pilot always wins | — | RC MANUAL refuses Mission/AI/start and hands PX4 back to MANUAL | `TestRCManualTakesPX4OutOfAuto`, `TestAgentRefusesMissionWhileManual` |
| I13 | Tuning only while disarmed, only listed parameters, only within range | `SET_PARAMETER` needs confirmation | Guard and adapter refuse while armed or out of range | `TestGuardSetParameterOnlyWhileDisarmed`, `TestTuningParameters` |

## 2. STOP_MOTION: a deliberate exception

STOP **needs no lease** and no confirmation, and is accepted in every mode, even with the E-stop engaged, because it only **reduces** risk. Another operator or a maintainer must be able to stop the robot even if the lease holder has lost contact.

STOP is still refused once expired (`expires_at`). An old STOP replayed late has no safety value and is a sign of a replay.

## 3. Hazardous commands

`ARM`, `TAKEOFF`, `MISSION_START`, `SET_MODE`, `RETURN_HOME`, `SET_OPERATING_MODE` and `SET_PARAMETER` need `confirmed=true` (the UI shows a confirmation dialog). That is only a UX barrier. Every precondition is still checked on the server and the edge (for example: a flying UAV cannot disarm, mission start must match the stored checksum, ARM needs ≥ 10 % battery).

## 4. Loss of contact

| Situation | Edge behavior (simulator) | Notes for real robots |
|---|---|---|
| Setpoints stop (> TTL) | `Hold()`: zero command, HOLD mode, a running mission becomes PAUSED | The MAVLink adapter switches PX4 to hold/loiter actively, it does not just stop sending |
| Network to the server lost | Same as above. Offline telemetry is dropped | On-link-loss behavior is a **per-vehicle contract** (PX4 failsafe parameters) |
| Lease revoked or expired during teleop | HOLD + `lease.lost` / `lease.expired` event | |
| Autonomous mission running, operator releases the lease | **The mission keeps running** (autonomy needs no lease). Stop it with STOP or `MissionAbort` | Needs a review for each real robot |
| Battery empty | Sim: HOLD (UAV: LAND) + CRITICAL `battery.depleted` event | The autopilot failsafe takes priority |
| Agent shutting down | `Hold("agent shutting down")` | |

## 5. Records and audit

- Every discrete command is stored in `control.commands` with its final state and refusal reason. Each command has an audit entry, including DENIED ones.
- Setpoints are not stored one by one (10–20 Hz). Instead there is the `orgcs_control_commands_total{kind="COMMAND_KIND_VELOCITY_SETPOINT"}` metric, and edge refusals are streamed through `WatchControl`. Lease acquire/release/revoke/expire are audited.
- Robots emit `command.*`, `watchdog.tripped`, `lease.*`, `parameter.changed` events, stored in `audit.robot_events`.

## 6. Checklist before driving a real robot

- [~] Per-robot hazard analysis: max speed, operating area, local failsafes, physical E-stop, person responsible on site. First version for `ugv-201`: [`safety/HAZARD_ANALYSIS.md`](safety/HAZARD_ANALYSIS.md).
- [x] The real adapter implements `Hold()` with the autopilot's own mechanism, tested against a fake PX4.
- [ ] Frame checks (FLU/FRD, ENU/NED) with real logs against the golden tests.
- [x] Time sync (NTP/chrony) on the robot. Skew > 2 s makes every command fail (fail-safe).
- [x] Robot NATS credentials use nkeys + auth callout, not dev passwords.
- [ ] Written operating approval.

## 7. Source-only Mission V2 nominal velocity profile (2026-11-25)

`mission-v2-velocity` is an explicitly selected custom-UGV profile; `off` and `mission` do not gain velocity; pending native mission cancellation is hardened in both control profiles. It is not stock PX4 Offboard. The user selected the existing NUC/CA/Mission V2 path and a forward-only first trial, with firmware unchanged. Nominal inputs enter upstream of the existing firmware CA arbitration and RC/Dock gates; no CA UART/configuration, PX4 firmware or Simulink model is written.

Typed `VelocityLimits.forward_only` and `min_turn_radius_m` are additive and enforced in the browser, server policy, independent Edge Guard and adapter. This profile accepts BODY_FLU X/yaw only, max nominal .25 m/s and .3 rad/s, radius ≥.86 m; reverse, lateral/vertical motion and pivot turns are rejected. These are nominal input limits, not measurements or a certified bound on the downstream CA/controller output.

The profile requires fresh healthy armed HOLD and fresh RC Mission selection. A confirmed explicit SetMode(HOLD) can prepare it from healthy MANUAL/HOLD with RC Mission consent; velocity never automatically arms or selects a mode. Existing RC takeover still changes PX4 to MANUAL. Guard rejection, operator RC and firmware local arbitration remain independent of browser permission gates.

A 20 Hz sender carries the remaining Guard command/lease lifetime into the existing 0.30 s Mission V2 receiver age field, with a 4 ms margin. Old samples expire by 250 ms or earlier Guard expiry. Input loss/STOP emits terminal zero frames retaining ownership; it never auto-releases into an older PF plan. Write/link faults require an observed disarmed state before recovery. The first-trial profile requires an observed disarm after any nominal input before native mission start/resume; there is no live 500 ms release handoff competing with the 250 ms watchdog. Re-arm and prepare the native mission only after that boundary. Pending start/resume remains cancellable by STOP, lease loss and command/lease deadlines. Cancellation is synchronized with actual AUTO/MISSION_START writes, cancels ACK/heartbeat waits and queues HOLD even if the cached mode still reads HOLD. The command subscriber remains available for STOP while start/resume waits. Completed autonomous missions retain the existing lease-loss policy; pending commands do not inherit that exception. A transport enqueue already in progress cannot be retracted; physical RC/failsafes remain essential.

Verification uses isolated unit/localhost-wire tests and the existing receiver core as a reference, not the complete Simulink plant, a full simulator E2E or physical hardware. Firmware compatibility, real CA stop/avoid behavior, actual yaw direction, RC/kill behavior and physical stopping remain on-site acceptance gates. Independent review and written operating approval from the existing checklist remain required before physical activation. No real-control approval is inferred from a green build.


## 8. Corrected manual authority contract — source only (2026-11-26)

The owner explicitly requires web MANUAL/MISSION/AI selection without RC power. In MANUAL, RC ON exclusively owns manual input and blocks remote input; RC OFF permits leased keyboard/gamepad/pointer. Mission is autonomous waypoints, not a keyboard permission gate. AI remains separate. `WEB_RC_EXCLUSIVE` and explicit fresh RC-link evidence distinguish this contract from legacy RC-selector behavior.

Control's telemetry cache, Edge Guard/adapter and firmware source enforce manual mode/authority independently. RC proof is not inferred from channel positions or missing network data. Stale receiver/watchdog evidence becomes UNKNOWN, never a repeatedly refreshed OFF. Mode transitions invalidate old manual watchdog/input generations; delayed old HOLD cannot stop a newer native mission. Normal key release sends bounded zero; input/network loss keeps the watchdog path. Source firmware gives local RC evidence priority before CA; existing local failsafe/arming checks are not bypassed.

Owner approval covers source changes/tests, including firmware source, **not flash/deployment of this correction**. Full current generated-controller target build and physical RC/CA/arming validation remain unverified. The prior Mission-gated deployment/read-only checks are not acceptance of this corrected requirement. [Contract and limits](MANUAL_AUTHORITY.md), [source-test report](reports/2026-11-26-manual-authority-correction.md).
