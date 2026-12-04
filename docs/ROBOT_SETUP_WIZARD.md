# Robot setup wizard (Phase G)

The wizard guides backend robot registration, Edge provisioning handoff, live-data inspection and optional GCS preferences. It reuses Fleet/telemetry streams, the existing registration API, Phase D capability inspection and Phase E configuration management. No new backend RPC or migration is required.

## Entry points and steps

- **Robots → Add robot** opens the backend wizard for a new UGV, USV or UAV. The existing demo workspace keeps its separate mock form.
- **Robot connection → Open setup wizard** resumes inspection for an existing robot without registering it again. The telemetry panel's **Connection settings** shortcut opens the same dialog.

1. **Register robot** uses `FleetService.RegisterRobot`. A member with `robot.create` becomes the owner. Backend validation remains authoritative. The robot ID is immutable. A successful response advances to the next step rather than implying that Edge is connected. Duplicate IDs and other failures retain the entered fields; retries require another explicit submission. While pending, fields/submission are disabled. Closing or changing backend/account aborts the browser request and ignores a late response; cancellation cannot undo a registration already committed by the server.
2. **Connect Edge** explains outbound messaging and links the operator to the enrollment runbook by repository path. Credentials are provisioned outside the browser using the existing secure enrollment workflow. An already connected NUC needs no reinstall or key rotation. The wizard never invokes shell commands, generates/accepts private seeds, changes keys or installs software. Generic ROS2 is explicitly NOT_IMPLEMENTED.
3. **Check live data** shows Fleet connection, enabled/connectivity state, telemetry freshness with elapsed age, quality/SIM, GPS validity and the current capability declaration. Observations update from the existing streams; the wizard creates no polling/reconnect loop. Selecting its robot lets the existing runtime supply selected-robot telemetry. A 500 ms display timer updates age and is cleaned up on unmount.
4. **Review setup** embeds the existing GCS preferences editor, including its permissions, validation, confirmation, version conflicts and history. Save/restore change backend preferences only; they do not configure PX4/NUC. Saving is optional. Finish closes the wizard and reports a setup review, not operational acceptance.

## Review gate and limits

Continue from live checks and Finish require a valid viewing session, a connected Fleet stream, an enabled ONLINE robot, FRESH known-quality telemetry, identity with a nonempty adapter name and a valid Phase D capability declaration. A real `ros2`/`ros 2` adapter label cannot pass while its implementation remains absent. Simulated identities are permitted for UI review and remain explicitly SIM; this never certifies hardware. Adapter names/declarations are robot reports, not proof of functional hardware integration.

The freshness calculation reuses server age plus browser monotonic elapsed time; a silent stream cannot remain fresh indefinitely. Revoked visibility, quarantine, missing/invalid capabilities and stale telemetry prevent completion. This is UI guidance, not an authorization boundary for robot operation; existing backend authorization and safety rules remain authoritative.

GPS is optional for setup review. Without a valid fix the wizard says so and invents no coordinates. This does not grant permission for GPS-dependent missions. Camera capability inspection is not proof of a decoded video stream. Keyboard/gamepad arbitration, RC precedence, physical safety, driving and field acceptance belong to separate phases.

Wizard progress is local to the open dialog. Closing and reopening an existing robot resumes at the Edge handoff rather than replaying registration. Unsaved field/editor drafts are not persisted by the wizard. Backend/account/robot changes isolate the component state. English/Korean labels and existing light/dark tokens are used, with a single-column step list on narrow screens.

## API references

See [API reference](API.md), [enrollment runbook](runbooks/ENROLL_ROBOT.md), [robot contract](ROBOT_CONTRACT.md) and [GCS configuration contract](MODULAR_CONFIGURATION.md). Fleet owns registration; Edge credentials are separate from GCS preference revisions. No changes to PX4, ROS2, NUC publishing rates or Edge safety are needed for this UI workflow.
