# UGV201 nominal velocity trial — deployed, physical acceptance pending

**Activation update (2026-11-25):** User approved Fleet/Control/Edge rollout with vehicle disarmed/power off. Fleet/Control and NUC Edge are deployed and verified read-only; actual UI shows the declared directional limits. Runtime firmware and CA acceptance remain required before physical motion. See [actual activation evidence](../reports/2026-11-25-velocity-activation.md).

The original preparation checkpoint below describes a source-verified candidate for the user's forward-and-steer trial through the existing NUC/PX4 Mission V2/CA path. It is not authorization to drive or evidence of hardware acceptance. No deployment, restart, arming, mission start or real setpoint was performed during the original software preparation checkpoint; subsequent approved activation is recorded above.

## Implemented route and limits

Browser keyboard/gamepad/pointer → existing Control lease/setpoint API → Edge Guard → existing PX4 USB MAVLink link → custom Mission V2 nominal input → unchanged firmware RC/Dock/CA arbitration. This uses DEBUG_FLOAT_ARRAY/MV2, not stock PX4 Offboard, ROS2 `/cmd_vel`, or a second owner of the USB/CA UART. Generic ROS2 adapter remains NOT_IMPLEMENTED.

The opt-in profile is `ORGCS_EDGE_MAVLINK_CONTROL=mission-v2-velocity`. Default `off` and existing `mission` do not gain velocity. It requires UGV plus explicit selector rules:

```dotenv
ORGCS_EDGE_RC_MANUAL=ch7>1700&&ch8<1300
ORGCS_EDGE_RC_MISSION=ch7<1300&&ch8>1700
```

The manual rule matches the observed NUC configuration; the Mission position comes from the existing vehicle documentation and must be confirmed on site. Preserve all other environment values and credentials. No RC/PX4/CA parameters or firmware are changed.

Nominal limits: BODY_FLU forward ≤0.25 m/s, yaw ≤0.3 rad/s and turning radius ≥0.86 m. Reverse, pivot, lateral and vertical commands are refused by backend, Guard and adapter; browser input is shaped to the same contract. These limits bound nominal requests. Existing downstream CA can supply different output; its observed configuration includes higher speeds. This is not a certified physical speed limit.

Fresh healthy armed HOLD, fresh RC Mission selection, a valid lease and current telemetry are required. Use the existing confirmed SetMode(HOLD) action to prepare from healthy MANUAL/HOLD with RC Mission consent. Velocity never arms or switches mode automatically. GPS was intentionally off; if PX4 requires position for HOLD/arming, establish its normal prerequisites. Do not bypass checks or change failsafe parameters.

## Candidate and rollout scope

See [verification report](../reports/2026-11-25-velocity-mv2.md) for exact image/binary hashes, exit codes and review result. Local candidate files are under `/tmp/ansl-velocity-release/`; a durable local copy is prepared at `backend/bin/mv2-velocity-5d1044561986/` (ignored build output). The manifest pins backend sources and compiled artifacts; any source change invalidates the candidate.

Activation needs only **Fleet + Control containers and NUC orgcs-edge**. Fleet must preserve the additive typed directional limits; Control must enforce them; Edge translates the setpoints. Other backend/infra services are unchanged. The candidate contains the current uncommitted backend snapshot, including earlier P0/D/E/H fixes, rather than only this adapter. This change adds no SQL migration; Fleet migration 0005 is already deployed. The frontend source/build contains the new contract and input shaping; reload its current local app after activation.

A later separately approved activation must:

1. Confirm the target is disarmed, stationary, with no active control lease. Confirm the actual installed custom firmware accepts the reference Mission V2 contract. Historical flash logs/reference source alone are insufficient. Establish a local operator with RC/kill authority and the agreed physical test arrangement.
2. Resolve invalid/stale CA and confirm its physical downstream behavior before wheel motion. A read-only 2026-11-25 observation received CA status **4 / INVALID**, arbiter **PF**, 80 samples each; this fails the CA readiness gate. No CA settings were changed.
3. Verify candidate hashes/version and current NUC binary/environment/service paths. Back up the current database and verify archive readability; back up `/usr/local/bin/orgcs-edge` and `/etc/orgcs/edge.env` in a root-only timestamped directory. Never print or copy credentials into the report.
4. Use the pinned `services.override.yml` and existing compose project/env/profile to recreate **only** `fleet control` with `up -d --no-deps --no-build --pull never fleet control`. Do not use `make up` or start/restart infrastructure. Keep the override for later compose operations so an old shared `dev` tag cannot silently replace the candidate.
5. Stage the verified x86_64 Edge binary, install to a sibling path and atomically rename to `/usr/local/bin/orgcs-edge`; avoid overwriting a running executable in place. Change only the control profile and explicit RC Mission selector in the private env, preserving the existing manual selector and all other settings. Restart **only** `orgcs-edge` after approval. Do not run another serial bridge/probe alongside the existing USB owner.
6. Observe logs, telemetry, stream authentication, Fleet capability roundtrip, Control directional rejection and UI capability limits without issuing motion commands. Confirm only the approved container IDs/Edge start changed. Stop and roll back if capability fields are missing, RC rules differ, the target/firmware cannot be established, or health regresses. This software smoke check does not establish CA or RC physical acceptance.

## Operator trial, separately authorized on site

Start with the agreed supported test setup and verified RC/kill behavior. Take a fresh lease, select the robot, confirm fresh RC/health/armed HOLD and enable the chosen browser input. Keyboard W moves forward; W+A/W+D steer while moving. A/D alone yield zero, and S cannot request reverse. Keep focus in the input panel. Gamepad requires centered stick with LB released, then hold LB and push forward; reverse/pivot are suppressed. Pointer uses forward curve controls. Releasing input stops sending; Space sends network STOP and disables input.

The 20 Hz Edge sender preserves the smaller remaining command/capability/lease deadline; it does not renew an old packet's TTL. Lost input emits terminal zero while retaining nominal ownership. Transport faults require an observed disarm before retrying. STOP is accepted/requested rather than proof of physical stopping; a queued transport write cannot be retracted. RC and local firmware remain the final independent authority.

After any nominal input, **stop, confirm stationary, disarm and let Edge observe that state before preparing a native mission**. Release/reacquire a lease if the input watchdog tripped. There is no live teleop-to-mission release train in this first trial. Prepare/re-arm using the normal local procedure before Upload/Start. Pending native start/resume, in both profiles, is cancelled by STOP, lease loss or command/lease expiry and queues HOLD even during an AUTO ACK wait. A completed autonomous start retains the existing autonomy lease policy.

Validate actual yaw sign, RC takeover, input loss, link loss, physical stopping, obstacle avoidance and mission/loiter behavior with logs before accepting the trial. Neither the unit tests, browser stubs, MAVLink wire test nor C++ receiver-core cross-check validates the complete Simulink plant or vehicle. C/F field completion remains pending those results.

## Rollback

While stationary/disarmed with on-site RC authority, restore the NUC's backed-up **binary and complete private env** and restart only orgcs-edge. The observed old profile is `mission`, with no velocity capability. Verify this declaration before reopening controls. Then recreate only Fleet/Control with `services.rollback.yml`, retaining the existing E migration/database data. Do not roll back schema or erase robot configuration. Record hashes, service IDs and health; verify unrelated services did not restart. This rollback was prepared, not exercised on the vehicle.
