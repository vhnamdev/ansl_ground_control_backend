# ANSL Ground Control — Project Goal

Updated: 2026-12-04 (KST)

This document defines the product objective, delivery priorities and acceptance criteria. It does not authorize deployment or robot operation. Current implementation and deployment evidence belong in [PROJECT_STATUS.md](PROJECT_STATUS.md); the broader original design is in [MASTER_PLAN_V1.md](docs/MASTER_PLAN_V1.md).

## 0. Current goals (December 2026)

Since 2026-11-28 the owner extended the product beyond single-robot control in three directions. These are the active goals, in priority order.

### G1. Team operation of heterogeneous robots
An operator types or speaks one request ("giải cứu khu này", "rescue the victim at …") and the GCS coordinates several robots of different types by role (UAV scouts; UGV supplies; quadruped approaches).
- Language understanding is a local NLU, not an LLM. It chooses tools and skills through a harness with READ / PROPOSE / STOP permissions. A planner allocates robots by cost (ETA, battery, capability) and replans on events.
- **Safety:** typed commands and **every proposal for a real robot need operator confirmation (Send)**. Only simulated robots may be auto-dispatched from robot events. STOP is always immediate.
- Two mission modes: **Explore** (unknown target: search around the team and widen) and **Known position** (pin or coordinates).
- The reasoning is visible: a small self-playing panel shows NLU → goal → skills/tools → proposals.
- **Acceptance:**
  - (a) In Gazebo, the UAV finds a victim and the UGV + quadruped reach it on A\* routes around buildings with no operator input after the scout is sent (done 2026-12-01).
  - (b) A single real UGV executes a Team "Known position" request indoors.
  - (c) Two real UGVs execute one Team request in a shared frame (blocked by G3.3).

### G2. Indoor / no-GPS navigation for the real UGVs
The robots must work where there is no GPS, using their LiDAR.
- Each robot runs SLAM (FAST-LIO) and an on-robot 2D map. The GCS shows each robot's map live: the "Indoor map" view has one tile per active robot.
- The SLAM pose is fed to PX4 as external vision, so the normal mission pipeline (and the NUC collision avoidance in AUTO) works indoors unchanged.
- **Losing SLAM must stop the robot.** The current requirement is that PX4 leaves AUTO within ~2 s; the CA stops at once when the LiDAR is lost.
- **Acceptance:**
  - (a) PX4 reports a valid global position from SLAM on both UGVs (done).
  - (b) A wheels-lifted mission runs with no spurious failsafe, and unplugging the LiDAR stops it (done on ugv-202).
  - (c) A 2–4 m mission on the floor with CA active reaches the waypoint on each UGV.
  - (d) Switching back to outdoor GPS operation is a documented, reversible parameter change.

### G3. Multi-robot mapping
Two robots explore different places; the GCS merges their maps by matching the overlapping walls.
- **G3.1** Merge two real SLAM maps on demand and keep refining as they grow (done: score 0.74, rotation found within 1° of the real 90°).
- **G3.2** Show the merged map with both robots and their trails (done, web "Merged map").
- **G3.3** Use the accepted merge as a **shared navigation frame**, so both robots report positions in one frame and missions and Team targets mean the same place for both. The alignment must go stale (the robot stops navigating) when a robot's SLAM restarts. Protocol defined; implementation pending.

### Constraints that still apply
- Never send ARM or motion commands on the owner's behalf. Vehicle-affecting actions (edge restart, flashing, parameter changes) only while disarmed and with the owner's go-ahead, with the armed check as its own step.
- Firmware changes only when the owner asks. Keep every change reversible and record the rollback.
- The robot's local safety loop (PX4 failsafes, NUC CA) must never depend on the GCS or the network.
- Do not edit the owner's ROS stacks (`multi_agent_ugv`, `pf_ca_ws`); add separate services next to them.

---

## 1. Product objective

Build **ANSL Ground Control**, a self-hosted web platform for monitoring, configuring, planning missions for and safely operating fleets of **UGVs, USVs and UAVs**.

An authorized operator should be able to use a browser in one location to monitor and operate a robot in another country, provided connectivity, permissions and that vehicle's operating prerequisites are satisfied. Geographic distance must not change robot identity, ownership or control authority. Internet connectivity must never become a dependency of the robot's local safety loop.

The first real-vehicle target is **UGV201 with PX4 + NUC/ROS2 and its existing collision-avoidance pipeline**. Support for additional vehicles must grow through explicit adapters and capability contracts, with separate verification for each integration.

## Binding mode and input behavior — owner clarification, 2026-11-26

- The web operator selects **MANUAL / MISSION / AI** without requiring RC to be powered on. Channel/switch positions do not select these product modes.
- **MANUAL:** RC on gives exclusive manual authority to RC and blocks keyboard/gamepad/pointer. RC off allows leased keyboard/gamepad/pointer control. RC state is independent of the selected operating mode.
- **MISSION:** autonomous execution of an uploaded waypoint mission. Manual keyboard input must never require Mission or be dispatched in Mission.
- **AI:** a separate mode; selecting it does not implement or start an AI executor.
- Receiver on/off must be evidenced by the vehicle, not guessed from centered channels, RC_CHANNELS presence or missing network telemetry. Unknown/stale evidence must not be treated as RC off.
- The previous Mission-gated velocity prototype does **not** satisfy this requirement. Its deployment/read-only checks do not constitute completion of the corrected Manual flow. The owner first authorized source/tests, later explicitly approved the pinned flash/deploy with the vehicle disarmed and propulsion power off, and then requested that execution stop. That stop now controls the work; it is not permission for automatic recovery or further operation.

## 2. Required user outcomes

| Area | Intended outcome |
|---|---|
| Fleet | Register UGV/USV/UAV robots, understand connection state, select a vehicle and inspect its actual capabilities. |
| Identity and access | Sign in, own/share robots, distinguish VIEW from DRIVE access, and enforce permissions server-side. |
| Maps | Show robots at valid reported GPS positions, follow a selected robot, and support robots in different regions. Invalid GPS must remain visibly invalid. |
| Mission planning | Create, edit, drag, reorder and remove waypoints; validate a plan before upload; distinguish a draft from the mission actually running. |
| Mission execution | Upload/version a plan, inspect acknowledgements and progress, and request start/pause/resume/abort only when permitted and supported. |
| Manual control | Select pointer, keyboard or gamepad input under one exclusive control lease, with dead-man behavior and explicit re-enable after interruption. |
| Telemetry and analysis | View live state, freshness, events and history; replay available data without replacing the live state. |
| Cameras and sensors | Display available camera feeds and declared sensor data, with explicit unavailable/stale states. |
| Configuration | Manage validated, versioned settings and understand whether they affect GCS behavior, desired configuration or actual robot behavior. |
| Setup | Guide registration, secure Edge provisioning, capability discovery and readiness review. |
| Appearance and language | Support light/dark themes, English/Korean, readable status indicators and responsive layouts. |

## 3. Architecture boundaries

### Browser / frontend

- Present the operator workflow, maps, telemetry, camera views, mission editor and configuration panels.
- Use the documented backend APIs and stream contracts. Mock data is confined to explicit demo/test use and must not appear to be live hardware data.
- Resolve controls from current capabilities, permissions, lease and reported state. Repeat checks at dispatch time.
- Reconnect authenticated streams using valid credentials; authentication failures must not create an unbounded reconnect loop.
- Keep planned, sent, accepted and observed-applied states distinct.

### Backend

- Own authentication, robot ownership/sharing, API authorization, fleet registry, mission versions, configuration revisions, history and audit records.
- Enforce lease ownership, supported commands, bounds, command expiry and stream authorization independently of the browser.
- Stop streams when credentials expire and stop delivery for resources whose access has been revoked.
- Keep telemetry/events, media and control as separate data paths. Use the versioned Protobuf contracts as the source of truth.

### NUC / Edge and vehicle

- Publish required robot telemetry, identity, capabilities and available sensor/media data.
- Translate approved backend requests through the selected adapter; independently enforce the local control contract and deadlines.
- Preserve PX4/local-controller safety, physical RC authority and existing collision avoidance.
- Do not install GCS business modules on the NUC merely because a new UI/backend feature exists. Change Edge only when data production, transport, protocol translation or robot-side behavior requires it.
- Treat saving GCS configuration as distinct from activating robot configuration. A robot-facing change requires an explicit contract and evidence of its result.

## 4. Non-negotiable control and data requirements

1. **Manual source is exclusive.** In MANUAL, RC on blocks remote manual input; RC off permits it under the control contract. Selecting a web mode does not depend on RC power. Preserve physical kill/local safety authority.
2. **One remote authority per robot.** Manual input sources share one exclusive lease; switching inputs cannot leave an old sender active.
3. **Old commands do not become fresh again.** Preserve remaining command and lease lifetime through buffering and transport; do not replay motion after reconnection.
4. **Input loss is handled locally.** Dead-man release, stale input, lost lease, RC takeover, focus loss and transport failure must lead to the defined safe behavior. Network STOP is not a physical E-stop.
5. **Capability is not permission or readiness.** A declared command still requires authorization and its current operating prerequisites.
6. **Unknown is not zero.** Missing/invalid/stale data must not look like a measured zero. Preserve timestamps, gaps, quality and measured/estimated/simulated provenance through history and replay.
7. **GPS validity is explicit.** Do not invent a position fix or use mock coordinates to suggest a physical robot is at a valid location.
8. **A request is not physical confirmation.** Sending a frame or receiving ACCEPTED does not establish movement, stopping, mode ownership or successful application.
9. **Robot isolation is required.** Selection, permissions, leases, stream events, mission progress and pending UI work must not leak across robots.
10. **Evidence is scoped.** Unit tests, browser stubs, wire tests, simulator tests and physical trials are different verification levels.

## 5. Delivery roadmap and exit criteria

The workstream labels below follow the current project plan. Their order is not a claim that every preceding workstream is complete.

| Workstream | Goal | Exit criteria |
|---|---|---|
| Frontend stabilization | Establish a reliable application baseline. | Relevant regression tests, typecheck, lint and production build pass; major navigation and state handling are reviewed. |
| P0 Security | Enforce authentication and changing access throughout stream lifecycles. | Expiry/revocation closes or filters streams correctly; cross-robot isolation, cleanup, concurrent changes and bounded reconnect are tested. |
| B01 Mission progress | Display the actual mission state. | Progress follows reported execution rather than the editor; failed/aborted/completed states remain accurate and isolated by robot. |
| B02 Mission controls | Provide explicit, guarded mission actions. | Capability/permission/lease/precondition checks and ACK handling are verified; the interface does not fabricate execution state. |
| B03 Mission replay | Review historical execution. | Available history can be loaded, sought and replayed; missing data and gaps remain visible; replay never issues commands or overwrites live telemetry. |
| C Telemetry & Analyze | Make live and historical data trustworthy and useful. | Audit field availability and provenance end to end; close live false-zero gaps; verify freshness, gaps, charts and asynchronous loading; record any deployment/migration evidence. |
| D Robot contract & capabilities | Add supported robot integrations through a shared contract. | Validate identity, protocol and capabilities; enforce limits independently in backend/Edge; verify UI gating and declaration changes. |
| E Modular configuration | Manage typed, versioned settings. | Validate modules, permissions, revision conflicts and restore; prove GCS consumers use saved preferences; do not imply desired settings were applied to a robot. |
| F NUC/PX4/Hybrid integration | Verify the real data/control path for the selected vehicle. | Document actual sources/frames/availability; verify the required adapter and deployment; collect separately authorized RC, stopping, link-loss, CA and mission evidence. |
| G Robot setup wizard | Make onboarding understandable and reviewable. | Registration, secure provisioning handoff, live capability discovery and readiness review work; incomplete provisioning is explicit. |
| H Multiple manual inputs | Support pointer, keyboard and gamepad safely. | Web modes independent of RC; MANUAL RC-on blocks remote input and fresh RC-off permits it; Mission/AI reject manual velocity. Exclusive input, neutral/dead-man, expiry and handoff regressions pass; target build and field acceptance are separate. |
| I Advanced vehicle configuration | Expose supported vehicle settings with clear application semantics. | Define the first supported parameter scope; enforce bounds and safe-state requirements; provide feedback/audit and confirm actual application where supported. |
| J AI & multi-robot cooperation | Add coordinated behavior after the core platform is dependable. | Deferred. Define authority, local safety interaction, contracts and acceptance criteria before implementation. |

## 6. Current baseline and priorities after an explicit resume

**Paused partial activation, 2026-11-26:** the requested product behavior remains unchanged: keyboard control with RC OFF, Web-selected MANUAL/MISSION/AI without requiring RC power, exclusive physical RC when ON, and normal confirmed Web ARM/DISARM preserving PX4 checks. These goals are **not yet accepted on the vehicle**.

- Source/session/receiver/neutral-readiness/output integration and full FMUv6X candidate build passed offline verification, including backend unit/race/vet/build,106 browser +10 unit tests, C++ sanitizers, actual selector and Go→C++ peer checks. [Candidate report](docs/reports/2026-11-26-manual-authority-candidate.md) describes that earlier software checkpoint; [PROJECT_STATUS.md](PROJECT_STATUS.md) supersedes its pre-activation NOT_FLASHED/NOT_DEPLOYED state.
- Candidate firmware SHA256 `5729ed415f07650bb48d15c0275d598b8fa9345d7f82a797c318290b5f040654` is flashed and bootloader-CRC verified. Pre-erase installed CRC matched the preserved original image. No firmware rollback was performed before the stop.
- NUC `orgcs-edge` is **inactive/dead, MainPID0**, with the old installed binary/profile `mission-v2-velocity`. New Edge/key are staged but not installed. **Do not start the old Edge against this unaccepted firmware/software pairing.** Candidate Fleet/Control/Telemetry are not deployed; their containers remain unchanged.
- The tested production Web bundle is serving port3000/HTTP200; Control's required telemetry subscription permission was hot-reloaded into NATS without restarting it. This partial software availability is not proof that remote driving is ready.
- The initial881-parameter raw backup/comparison is invalid for integers because the reader took MAVLink2 header bytes as values. The corrected complete-frame reader passed V1/V2 tests and captured876 current indexed parameters, disarmed. Five missing names remain unresolved: `CA_AIRFRAME`, `CA_ROTOR_COUNT`, `CA_SV_CS_COUNT`, `LND_FLIGHT_T_HI`, `LND_FLIGHT_T_LO`.
- Comparison of376 original decoded REAL32 values to corrected current raw frames flagged `MIS_TAKEOFF_ALT`, `NAV_FW_ALT_RAD`, `EKF2_ANGERR_INIT`, `NAV_LOITER_RAD`, `EKF2_GBIAS_INIT`; cause/significance remains unverified. No calibration/parameter restoration should use invalid rows. No PARAM_SET was issued; do not infer that every stored value was preserved merely from firmware CRC or absence of explicit writes.
- A baseline recovery/recheck script was prepared, **not executed**. Original/private backups, corrected raw frames and flash records are preserved at the paths in PROJECT_STATUS. The privileged SSH session was closed when work stopped.
- No real ARM/DISARM, mode-selection, velocity or mission command was sent. Maintenance reads and the approved bootloader reboot/flash did occur. Physical RC takeover, CA, yaw/stopping, input/link loss, boot entropy and timing acceptance remain pending. Native Mission retains its original CH5 output permission and normal position requirements; AI has no executor.

No operational steps below may run until the owner explicitly resumes:

1. Review preserved raw frames and parameter snapshots with a second parser. Resolve missing names and the flagged REAL32 comparisons; distinguish used-parameter enumeration, parser issues and actual configuration differences. Preserve all original evidence; never silently write/restore calibration to make the audit green.
2. Agree a verified firmware/parameter recovery or continued paired rollout with the owner. Obtain an accurate baseline comparison before accepting the candidate configuration. Old staged preparation metadata must not be blindly reused.
3. Only after that gate passes, install the matching protected key/Edge and pinned backend image, then verify read-only identity, freshness, physical RC state, receiver epoch and UI compatibility. Keep CA/PWM/gains/arming/failsafe requirements intact.
4. With appropriate on-site authorization, separately verify normal RC-OFF Web ARM/DISARM, explicit Enable, keyboard steering, dead-man/focus/link/lease loss, STOP, actual stopping and RC priority. Mode selection must not arm; keyboard must not require Mission or an RC transmitter.
5. After Manual acceptance, inspect the existing Mission CH5 permission and establish normal outdoor GPS/local/global position, mission and CA prerequisites before testing waypoint execution. Selecting MISSION is not mission start and is not proof of RC-free autonomous actuation.
6. Complete C/F field evidence only from those actual results. Keep Phase I and J deferred during this stopped control workstream; do not restart Qwen or commit/push.

Do not mark a field milestone passed because a software check or a firmware upload succeeded.

## 7. Definition of done

A workstream is complete only for the verification level actually demonstrated:

- [ ] Expected operator behavior and its backend/Edge contract are documented.
- [ ] The required API and UI exist together, including permissions, unsupported states and error handling.
- [ ] Relevant unit/regression/integration checks, formatting and builds pass, with actual commands and exit codes recorded.
- [ ] Contract changes are generated and compatibility-checked; schema changes have an appropriate migration.
- [ ] Control/safety changes have an independent review, regression scenarios and an updated safety boundary.
- [ ] Live deployment, when authorized and required, has a pinned artifact, backup/rollback procedure and post-deployment checks.
- [ ] Hardware-dependent claims have separately authorized physical evidence; simulator or mock results are identified as such.
- [ ] Remaining limitations, known failures and unrun checks are explicit.
- [ ] [PROJECT_STATUS.md](PROJECT_STATUS.md) and relevant API/operator documentation reflect the result.

Use precise labels such as **SOFTWARE_VERIFIED**, **DEPLOYED**, **READ_ONLY_INTEGRATION_VERIFIED**, **FIELD_PENDING**, **NOT_IMPLEMENTED** and **DEFERRED**. Do not collapse them into an unsupported “done” claim.

## 8. Scope and change discipline

- The latest owner stop takes precedence over prior deployment authorization. Finish this documentation update only; wait for an explicit resume before further work. Do not interpret a prepared recovery script as an instruction to execute it.

- Keep existing uncommitted work. Do not delete/recreate unrelated files or reset the workspace to simplify a task.
- Respect the separate frontend repository and preserve the shared API contracts.
- Do not restart Qwen. Do not commit/push, expand a deployment, restart additional services or send real robot commands without authorization covering that action. Existing explicit authorization remains valid for its scope; routine software decisions do not require repeated approval.
- Do not modify PX4/Simulink firmware, CA configuration or local safety logic beyond an explicitly approved change. A new document is not an operating approval.
- Do not invent deadlines, fleet capacity, Internet latency guarantees or production SLOs. Establish measurable targets from agreed deployment requirements and representative tests.
- Keep credentials out of documentation, reports, source code and committed artifacts.

## 9. Supporting documents

- [Current project status](PROJECT_STATUS.md)
- [Original master plan](docs/MASTER_PLAN_V1.md)
- [Architecture](docs/ARCHITECTURE.md) and [API reference](docs/API.md)
- [Frontend operation and mandatory display rules](frontend/README.md)
- [Safety boundary](docs/SAFETY_BOUNDARY.md)
- [Robot capability contract](docs/ROBOT_CONTRACT.md)
- [Modular configuration](docs/MODULAR_CONFIGURATION.md)
- [Robot setup wizard](docs/ROBOT_SETUP_WIZARD.md)
- [Manual control contract](docs/MANUAL_CONTROL.md)
- [UGV velocity operator/runbook](docs/runbooks/UGV_VELOCITY_MV2.md)
- [Actual velocity activation evidence](docs/reports/2026-11-25-velocity-activation.md)
