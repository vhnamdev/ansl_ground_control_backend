# UGV201 Web Manual candidate: activation and first bench acceptance

**Not an operating authorization.** Prepared2026-11-26; [artifact hashes and source/test evidence](../reports/2026-11-26-manual-authority-candidate.md). Approval must identify the candidate firmware, coordinated software rollout and on-site safe state. Keep propulsion unable to move the vehicle during initial checks. A network STOP is not a physical emergency stop.

## Prepared artifacts

Private directory: `/home/ansl/.local/state/ansl-authority-candidate-20261126/`.

- `manifest.json`, `firmware-manifest.json`, `firmware-build.log` pin actual source/binary/build evidence.
- Firmware `firmware-candidate.px4`: SHA256 `5729ed415f07650bb48d15c0275d598b8fa9345d7f82a797c318290b5f040654`.
- Edge `orgcs-edge`: SHA256 `ba37d4e4a441bfe88595099b81bba2dee063d7e0cc6596942c87f87c070249df`.
- Server `orgcs/server:manual-authority-44e8a0b59f26`; immutable image ID is in the manifest and override.
- `frontend-build.tar.gz`: tested production UI; use matching dependencies/configuration.
- `services.override.yml` pins **fleet/control/telemetry only**; rollback pins their observed prior image IDs.
- `manual-authority.key` is a private32-byte binary file; firmware was built with its matching header. Never print it or put it in Git, logs, a public artifact or chat.

## Before any activation

1. Obtain separate approval and confirm local operator/physical kill, stationary/disarmed state and a safe setup that prevents unintended vehicle movement. Verify Pixhawk/NUC identity, actual installed firmware baseline and supported recovery. The supplied baseline binary hash alone does not identify the installed image.
2. Export/backup actual PX4 parameters and installed baseline through the normal approved mechanism; record hashes without changing parameters. Preserve the original `.slx`, authoritative target and all existing PX4 modifications.
3. Pin current container image IDs/start times and privately back up NUC Edge binary, complete `/etc/orgcs/edge.env` and service configuration. Prepare normal firmware recovery, not an assumed downgrade/parameter reset. Database/schema changes are not part of this candidate.
4. Check local/Edge/backend clock synchronization; browser input expiry is server-anchored. Conservative skew rejection must be fixed at the clock source, not by extending command/lease authority.
5. Review Control's required source NATS permission for `robot.*.telemetry.state` against the live configuration. Apply only an approved necessary permission delta. Avoid `make up` or infrastructure restarts; a NATS reload/restart is a separate named action if required.

## Coordinated approved activation

1. Recheck hashes/private key pairing. Flash only the approved FMUv6X candidate through the existing supported procedure. Do not force arming, disable estimator/RC failsafes or change CA/PWM/gains to conceal an integration failure.
2. While control is disabled, activate the prepared matching backend/UI and Edge. Recreate only `fleet control telemetry` using the existing Compose project plus the pinned override, `--no-deps --no-build --pull never`. Preserve all unrelated services. New UI with old firmware must stay closed.
3. Install the Edge binary atomically from a sibling path. Preserve all unrelated private environment values. Select `ORGCS_EDGE_MAVLINK_CONTROL=manual-v2`; set `ORGCS_EDGE_MANUAL_KEY_FILE` to the protected key file (owner-readable0600). Legacy RC selector variables do not select product modes in this profile. Restart only the approved Edge service.
4. Keep the existing serial owner; do not launch a competing USB bridge/probe or alter the NUC CA process. Verify health and Fleet declaration/typed RC/receiver epoch through the real API and UI before enabling inputs.
5. Record actual rollout IDs/hashes/start times and compare unrelated services. Stop and roll back if identity, key pairing, capabilities, epoch, normal preflight health or neutral outputs are not established.

## Bench/read-only checks, then separately approved movement

- With RC OFF, select MANUAL on Web. Acquire the normal lease. Confirm physical RC OFF evidence is fresh, receiver epoch nonzero and native PX4 mode MANUAL. No transmitter/channel prerequisite is permitted for this workflow.
- Observe authenticated **neutral** SOURCE_ANSL_WEB through the normal manual selector while the lease is live. Without keyboard/gamepad/pointer Enable, nominal drive ownership/output must remain neutral, including with stale/high CH5 values. Reboot/restart tests must demonstrate a new epoch; missing RNG or stale local watchdog must remain closed.
- Use the Web ARM confirmation only under the approved safe setup. Observe normal PX4 acknowledgement and fresh armed heartbeat; a rejection remains a rejection. Selecting mode or Enable alone must not arm. Verify normal Web DISARM and its observed state. Do not use force magic values or change safety/USB/preflight parameters in this trial.
- Enable keyboard deliberately and keep focus in its panel. Forward profile: W; W+A/W+D steer while rolling. S/reverse and pivot turns remain disabled. Ordinary release sends fresh zero samples while enabled; focus/input/transport/lease/RC interruption disables the source. Enable again after interruption/new epoch. Source handoff may require a second explicit Enable after END is observed.
- Confirm actual motion direction, nominal-to-CA routing, CA health/obstacle behavior, neutral PWM/output, physical stopping and stopping time. CA previously reported INVALID with LiDAR off; check its actual present state. Software limits bound requests, not measured speed.
- Verify RC ON immediately removes Web drive ownership; physical RC keeps its original CH5/switch behavior. Turning RC OFF must not replay held keys/sticks or restore an old session. Test UNKNOWN/stale receiver evidence as well.
- Exercise dead-man, focus loss, source/device loss, browser/network/lease loss, STOP, stale/reordered packets and module restart in a controlled sequence. Validate physical results; an ACCEPTED/zero packet is not proof of stopping.

## Later outdoor Mission trial

First stop, verify stationary and disarm after the manual trial. Selecting MISSION is a separate Web action and does not execute a mission. Establish normal GPS/local/global position, mission validity and CA prerequisites before Upload/Start. Native Mission's original CH5 output gate is retained; RC-free mission actuation is **not** certified by this keyboard candidate. Inspect and agree that source-permission behavior before the outdoor trial. AI selection does not implement an AI executor.

## Rollback

With the vehicle stationary/disarmed and local authority available, restore the privately backed-up complete Edge binary/env/service and the approved firmware baseline/parameters using the normal recovery procedure. Restore only the three pinned backend services with `services.rollback.yml`; preserve data/schema and unrelated services. A new UI against legacy Edge/firmware must remain unable to send corrected Manual input. Record restored hashes, health, RC/neutral evidence and unrelated service identity. The rollback procedure is prepared, not physically exercised.
