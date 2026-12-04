# Robot contract and capabilities

Phase D uses the existing URP v1 messages. No new RPC, database migration or inferred vehicle feature is required. Fleet's existing GetRobot/ListRobots/WatchFleet expose Robot.identity and Robot.capabilities to clients. An announcement is a declaration of support, not permission to operate or evidence of hardware validation.

## Support, authority and availability

These are separate conditions:

1. **Support:** an explicit, valid CapabilitySet declares the exact command, mission item, telemetry, sensor or camera. A UGV/USV/UAV label or adapter name never grants a command.
2. **Authority:** server permissions and robot ownership/DRIVE sharing determine who may use that feature. A viewer can inspect the contract but cannot acquire control because a command is listed.
3. **Live availability:** connectivity, enabled state, lease ownership, telemetry freshness, allowed modes, watchdog/E-stop and RC/autopilot state still apply. The Edge remains the final safety boundary. RC precedence is unchanged.

An absent set means **not announced/unknown**. An explicitly empty set means **observation only**. Both prevent capability-dependent operations. STOP retains the existing server safety exception: it does not require a declared capability or a lease, but still requires the existing authentication/permission/robot-access checks. Network STOP is not a physical E-stop.

## Ingestion rules

`urp.ValidateAnnounce` checks authenticated subject/header identity, supported UGV/USV/UAV vehicle type, URP protocol range, finite numbers and `ValidateCapabilities`. Fleet continues checking that announced vehicle type matches the registered type. Invalid announcements are rejected before modifying the accepted registry/persistence or publishing a fleet event; the previous accepted declaration remains available. The diagnostic UI therefore shows the last accepted declaration, not a claim that every subsequent announcement was accepted.

`ValidateCapabilities` enforces:

- An explicit capability set, including empty observation-only sets.
- Nonzero, unique control kinds; unique nonblank mode names; each allowed mode must be declared in modes, with no duplicates. Empty allowed_modes means any mode.
- Velocity setpoints require a Cartesian ENU/NED/BODY_FLU/BODY_FRD frame, explicit finite nonnegative X/Y/Z/yaw limits with at least one movable axis, and a positive setpoint_timeout_ms. A zero axis limit means that axis is unsupported. The current web teleop uses BODY_FLU only; other declared frames are visible in diagnostics and do not authorize BODY_FLU input.
- Telemetry kinds must be nonzero and unique; rates must be finite and nonnegative. Zero means rate not declared.
- Sensor IDs must be nonblank and unique, sensor kind nonzero, rates finite/nonnegative. Camera IDs must be nonblank and unique. Missing optional camera dimensions/codec are displayed as unknown.
- Supported missions must declare nonzero, unique item kinds. max_items=0 retains the existing server default (500). geofence=false does not grant geofenced mission support.

Positive unknown enum extensions are retained for additive URP compatibility. They never imply a known command; an unknown mission item cannot execute through the current mission validator. The current vehicle types remain UGV, USV and UAV. No new compatibility handshake or version field has been invented.

## Server enforcement

Lease acquisition rejects unavailable or malformed contracts. Setpoints validate the current capability's frame and limits before sequence allocation/publishing. Discrete commands resolve current capabilities, and SET_MODE must target a mode actually listed by the robot; denials retain the existing persisted/audited command-result behavior. Existing ownership, RBAC, confirmation and lease checks remain in place.

Robot-targeted missions require explicit mission support, announced item kinds, declared item-count limits and geofence support. Missing capabilities no longer grant vehicle defaults for a targeted operation. A draft without a target robot can still be checked against the vehicle profile. Upload revalidation uses the current robot declaration. Actual mode/RC state and final command execution remain independently enforced by the Edge; the backend does not invent that state from capabilities.

## Frontend behavior

Select a robot, then open **Capabilities** in the telemetry panel. It shows vehicle type, model, adapter/firmware/agent versions, protocol range, announcement timestamp, SIM provenance, command kinds, velocity frame/limits/watchdog/allowed modes, mission limits and item kinds, telemetry rates, sensors and camera descriptors. Unknown/observation-only/invalid contracts have distinct labels. Labels are available in English and Korean, using the existing light/dark theme.

`src/lib/robot-contract.ts` provides shared contract validation and resolvers for control, keyboard teleop, operating mode, parameters, mission controls/planner and fleet projection. Unknown support is unavailable; positive unknown enum values do not enable old UI actions. Dangerous confirmations recheck current capability before dispatch. A changed velocity declaration invalidates a running teleop send loop even when a panel is not mounted. Only a new deliberate input can restart it.

Capabilities describe adapter-declared support, not that the adapter implementation, physical connection or deployment has passed validation. In particular, ROS2 remains NOT_IMPLEMENTED; Phase D does not implement its bridge. Configuration management, setup wizard, multi-input arbitration and advanced vehicle configuration remain E–I work.

Verification evidence and actual exits: [Phase D report](reports/2026-11-25-phase-d-robot-contract.md).
