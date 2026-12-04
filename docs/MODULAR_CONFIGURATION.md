# Modular configuration management (Phase E)

Phase E manages **desired, versioned settings** for an individual robot. Saving or restoring configuration does not deploy, activate or change any setting on the NUC, PX4 or ROS2. No Edge command, adapter restart, environment-file write or capability announcement is generated. The present modules are GCS preferences; using them in the GCS belongs to E and does not require installing those modules on the NUC. Robot-side configuration changes are a separate scope.

The phase was supplied as a title rather than a detailed specification. This implementation takes the conservative management scope: typed modules, backend validation/persistence, version history, restore, access control and an editor. It does not claim a generic arbitrary-parameter editor or live configuration transport.

## Modules and schema

The typed wire contract is `proto/orgcs/api/v1/configuration.proto`. ConfigurationModules requires `schema_version=1`; absent modules mean unconfigured, not false telemetry values or unsupported capabilities. All modules are optional, including an explicitly empty document for clearing desired settings. They share one document revision, so concurrent edits to different modules cannot silently overwrite each other.

| Module | Fields | Validation |
|---|---|---|
| Telemetry | max_rate_hz, history_window_minutes | Announced telemetry required; rate >0 and ≤50 Hz; window 1–1440 minutes |
| Mission defaults | default_speed_mps, acceptance_radius_m | Announced mission support required; speed >0 and ≤UGV 3 / USV 5 / UAV 15 m/s, further narrowed by a declared positive forward velocity limit; radius >0 and ≤100 m |
| Camera | preferred_camera_id, show_overlay | Preferred ID must exist in the current camera declaration; no arbitrary URL or credentials |

All numeric values must be finite. Unknown schema versions or unknown module fields are rejected. Existing capability validation from D applies when any module is present. Configuration does not grant capabilities or permissions. Stored settings are desired values, not measured telemetry and not proof that a vehicle/adapter has applied them. The telemetry request rate is not a guaranteed physical sensor rate.

These settings are consumed by the GCS after loading the latest configuration on robot selection or successful save/restore/reload. Selected telemetry uses max_rate_hz and history uses the configured window. Other robots retain a separate 2 Hz overview stream. New mission drafts and waypoints snapshot current speed/radius defaults; existing drafts/points stay unchanged. Camera preference selects an available camera and sets default map overlay visibility; local view overrides remain available. Reconfiguring viewer streams does not recreate the control lease/session or change any NUC publishing rate.

## API and authorization

Five additive unary methods on the existing FleetService use the existing authentication interceptor and Fleet routing:

| RPC | Access | Behavior |
|---|---|---|
| GetRobotConfiguration | robot.view + current visibility | revision=0 fetches latest; positive revision fetches that snapshot. No saved configuration returns revision 0 with schema 1 and no modules. A nonexistent requested revision returns not_found. |
| ValidateRobotConfiguration | robot.view + visibility | Returns valid and field-path issues without saving anything; checks the last accepted in-memory capability declaration. Save/restore repeat validation against the current DB declaration. |
| SaveRobotConfiguration | robot.create + member owner | Full replacement of desired modules, with mandatory expected_revision comparison (0 for the initial save). Returns the new snapshot. |
| ListRobotConfigurationRevisions | robot.view + current visibility | Newest first, page_size default 20/max 50, exclusive before_revision cursor; next_before_revision=0 ends pagination. |
| RestoreRobotConfiguration | robot.create + member owner | Loads source_revision for the same robot, revalidates current capabilities and appends a new revision using expected_revision. Existing history is retained. |

A DRIVE share does not grant configuration editing. Admins can inspect visible configuration but do not inherit member/owner editing permission. Invisible robots return not_found. Revisions are positive signed-64-bit values on the database side; API values beyond that range are rejected. Notes are trimmed and limited to 500 Unicode characters.

## Persistence and concurrency

Fleet owns `robot_configuration_revisions` in its existing schema. Migration `0005_configuration.sql` adds an append-only-by-API snapshot table keyed by (robot_id, revision), with typed protobuf JSON modules, timestamp, actor, note and restore provenance. No head row or separate configuration service is required; the indexed latest revision determines the head.

Writes take the same per-robot PostgreSQL advisory lock as ownership changes, then lock the robot row while checking ownership, current capabilities, expected revision and the new document. A stale owner in an API cache cannot write after a committed ownership transfer. Only one concurrent save against a given revision succeeds; the other returns aborted. Current database visibility is also checked for stored reads, including after an unshare. Authority is checked at the operation boundary; already-returned data cannot be retracted.

Restores are normal new saves: they can fail because the current camera/mission capability disappeared. Failed validation/conflicts/revoked ownership do not create history entries. The write path never updates live identity/capabilities. Success is audited through the existing audit publisher with revision/schema/source metadata, without putting module payloads or notes into audit details. Database administrators can still modify tables directly; this is application-level immutable history, not tamper-proof storage.

## Frontend

Select a backend robot and open **Configuration** in the telemetry panel. The owner can include/remove modules, edit typed fields, validate, confirm a new revision, inspect older snapshots and restore one as a new revision. Viewers see disabled fields and have no save/import/restore actions. Fields are offered using the capability contract; authoritative save validation remains on the backend.

Conflicts retain the draft and require an explicit reload; replacing an unsaved draft requires confirmation. There is no automatic mutation retry. Aborted loads/validation cannot overwrite a newer request. Robot/account/backend URL changes isolate editor state. English/Korean labels and mobile layout are covered by regression tests; changing language preserves the unsaved draft.

Export contains only `{format: "ansl.robot-config.v1", robotId, modules}`. It does not export credentials or server revision/actor metadata. Import accepts at most 64 KiB, checks the selected robot and exact format, rejects unknown fields/schema versions, and changes only the draft. Validation and confirmed save are separate actions. A file for another robot is not silently adapted. The system is not a secret store: users must not put passwords, tokens or private keys in notes/IDs.

An older server without these RPCs shows configuration management as unavailable without a reconnect/request loop. Backend rollout and migration are prerequisites; this work did not perform them on the running stack.

Subsequent activation on 2026-11-25: the user approved a Fleet-only rollout, migration 0005 is applied, and configuration read/validation/history plus the real Configuration UI now pass against the live gateway. Save/restore retain their isolated integration evidence; no live robot settings were changed for testing. See [activation results](reports/2026-11-25-configuration-api-activation.md).

## Verification and later phases

See [Phase E report](reports/2026-11-25-phase-e-modular-configuration.md) for actual exit codes, isolated database evidence and test coverage. The database test creates and removes its own temporary PostGIS container with a dedicated database, random localhost port and tmpfs storage. It does not use project volumes, NATS, robot IDs or data from the dev stack.

F–I still need their own specifications and acceptance: PX4 + NUC/ROS2 integration, setup wizard, keyboard/gamepad arbitration with RC highest priority, active configuration transport and advanced vehicle settings. ROS2 remains NOT_IMPLEMENTED. No hardware or full simulator E2E validation is claimed by E.

## User clarification after the initial E checkpoint

The NUC supplies data through Edge; GCS modules belong on the backend/UI. Telemetry max_rate_hz here is a browser subscription/coalescing request, not an instruction to change PX4 publishing frequency. Mission defaults are planner inputs; camera selection/overlay are GCS display preferences. Their editor/storage and GCS consumer integration are now software-verified; the earlier pending integration checkpoint is superseded by the [completion report](reports/2026-11-25-phase-e-gcs-consumers.md). Changes to the NUC are needed only when required data production, protocol support or robot-side behavior changes; changing values in an already supported message does not by itself require redeploying NUC code.

The configuration cache is scoped to the current backend API/session and robot, and only accepts non-older revisions. Other sessions get current values on selection or explicit reload; there is no config push stream. No camera publisher or sensor settings are changed by GCS preferences. Existing backend/Edge freshness and RC safety rules still govern control.
