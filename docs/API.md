# API reference (browser-facing, `orgcs.api.v1`)

Source of truth: [`proto/orgcs/api/v1/*.proto`](../proto/orgcs/api/v1). This page summarizes the permissions and behavior of each RPC.

**Protocol**: ConnectRPC over HTTP/1.1 or HTTP/2, endpoint `POST {base}/orgcs.api.v1.<Service>/<Method>`. Both JSON (`application/json`) and binary protobuf (`application/proto`) are accepted. Server streaming uses `application/connect+json|proto`. gRPC and gRPC-Web work too.

**Auth**: every RPC needs `Authorization: Bearer <access_token>` (Keycloak), except `RequestPasswordReset` and `EnrollmentService.Enroll`. With `ORGCS_AUTH_MODE=dev` the server also accepts `Bearer dev:<user>`. `/healthz`, `/readyz` and `/metrics` are plain HTTP.

**Robot scope**: a user sees the robots they own and the robots shared with them. The `admin` sees every robot. Robots outside your scope return `not_found`, exactly like robots that do not exist.

```bash
# curl example (JSON)
curl -X POST localhost:8080/orgcs.api.v1.TelemetryService/GetLatestStates \
  -H 'Authorization: Bearer dev:member1' -H 'Content-Type: application/json' \
  -d '{"robotIds":["ugv-001"]}'
```

## Permissions by role

There are three roles: admin, member, viewer. A role permission is necessary but not sufficient: the user also needs access to **that robot** (owner, or shared for viewing/driving).

| Permission | admin | member | viewer |
|---|:-:|:-:|:-:|
| `robot.view`, `mission.view`, `media.view`, `alert.view` | ✓ (every robot) | ✓ (own or shared robots) | ✓ (shared robots) |
| `robot.create` (create/edit own robots, set keys), `robot.share` | | ✓ | |
| `mission.edit`, `mission.publish`, `mission.upload` | | ✓ (needs drive access) | |
| `control.lease`, `control.command` | | ✓ (needs drive access) | |
| `control.stop` | ✓ | ✓ (needs drive access) | |
| `control.revoke`, `fleet.maintain` (quarantine, transfer), `audit.view` | ✓ | | |
| `user.manage` (create/delete accounts, reset passwords) | ✓ | | |
| `alert.ack` | ✓ | ✓ | |

The admin **never** drives or runs missions. A user who forgot their password asks from the sign-in page; an admin approves the request and Keycloak emails a reset link.

Dev accounts (password `dev-password`): `admin`, `member1`, `member2`, `viewer1`.

## IdentityService

| RPC | Permission | Notes |
|---|---|---|
| `GetMe` | signed in | Returns `roles`, `groups`, `permissions` |

## FleetService

| RPC | Permission | Notes |
|---|---|---|
| `ListRobots` | `robot.view` | Filter by `vehicleType`, `site`, `tag` |
| `GetRobot` | `robot.view` | |
| `RegisterRobot` | `robot.create` (member) | Whoever registers the robot **owns it**. `robotId` matches `^[a-z0-9][a-z0-9-]{1,62}$` ([runbook](runbooks/ENROLL_ROBOT.md)) |
| `UpdateRobot` | owner | Name, site, tags |
| `ShareRobot` / `UnshareRobot` | owner (`robot.share`) | VIEW for members/viewers, DRIVE for members only. Losing DRIVE revokes the lease |
| `TransferRobot` | `fleet.maintain` (admin) | The new owner must be a member |
| `SetRobotKey` | owner | Public nkey (`U…`). NATS admits the robot through **auth callout** only while it has an owner and is enabled. Replacing the key drops the old connection |
| `CreateEnrollmentCode` | owner | Returns a single-use `XXXX-XXXX` code valid for 10 minutes; a new code invalidates older unused codes. Requires `ORGCS_ROBOT_NATS_URLS`, otherwise returns `failed_precondition`. |
| `RevokeRobotKey` | owner or admin | `reason` required. The robot is disconnected at once |
| `SetRobotEnabled` | `fleet.maintain` | Disabling (quarantine) needs a `reason`. Quarantined robots get no lease, no commands (except STOP), no uploads |
| `WatchFleet` ⇶ | `robot.view` | Snapshot, then `upsert` / `removedRobotId` |

`Robot.connectivity` is derived from heartbeats (`robot.<id>.health`, about 1 Hz) on the **server clock**: STALE after 3 s, OFFLINE after 10 s (configurable).

## EnrollmentService

| RPC | Permission | Notes |
|---|---|---|
| `Enroll` | public, per-IP rate limited | Exchanges a one-time code and locally generated NATS user public key for `robotId`, robot-facing NATS URLs (`ORGCS_ROBOT_NATS_URLS`), and the configured robot NATS CA PEM. All enrollment failures use one generic error. |

## TelemetryService

| RPC | Permission | Notes |
|---|---|---|
| `GetLatestStates` | `robot.view` | Empty `robotIds` means every visible robot |
| `WatchTelemetry` ⇶ | `robot.view` | `maxRateHz` in (0, 50], default 10. Latest-wins coalescing. `FreshnessChange` is never coalesced |
| `GetStateHistory` | `robot.view` | 1 Hz samples. Range ≤ 7 days. `maxPoints` ≤ 10000, default 2000 |

Freshness uses the server receive time: FRESH < 2 s ≤ STALE < 10 s ≤ OFFLINE.

## MissionService

| RPC | Permission | Notes |
|---|---|---|
| `CreateMission` | `mission.edit` | Validated on creation |
| `GetMission`, `ListMissions` | `mission.view` | Paged with `pageToken` |
| `UpdateMission` | `mission.edit` | A wrong `expectedRevision` returns `aborted` |
| `DeleteMission` | `mission.edit` | Soft delete. Published versions are kept |
| `ValidateMission` | `mission.view` | Pass `missionId`, or a `plan` to validate it directly |
| `PublishMission` | `mission.publish` | Validated again; ERROR issues return `failed_precondition` |
| `ListMissionVersions`, `GetMissionVersion` | `mission.view` | Versions are immutable |
| `UploadMission` | `mission.upload` + DRIVE on the robot | The robot must be ONLINE and enabled. Waits up to 5 s for the ACK and compares checksums. `requestId` (≤ 64 chars `[A-Za-z0-9-]`): retrying with the same id returns the original upload instead of sending again; the same id for a different request is `invalid_argument` |
| `ListUploads` | `mission.view` | What actually runs on the robot |
| `ImportQgcPlan` | `mission.edit` | QGC `.plan` v1. Unsupported items are skipped and reported in `warnings` |
| `ExportQgcPlan` | `mission.view` | The current draft or a given `version` |

Validation codes (`ValidationIssue.code`): `mission.name_required`, `mission.empty`, `mission.too_many_items`, `mission.vehicle_type_required`, `item.kind_unsupported`, `item.position_missing`, `item.position_invalid`, `item.speed_out_of_range`, `item.acceptance_out_of_range`, `item.hold_out_of_range`, `item.outside_geofence`, `item.inside_exclusion`, `item.duplicate` (warning), `item.long_leg` (warning), `leg.crosses_exclusion`, `leg.leaves_geofence`, `geofence.*`, `uav.takeoff_first`, `uav.no_landing` (warning), `uav.altitude_reference`, `uav.altitude_non_positive`, `uav.altitude_above_fence`, `robot.vehicle_type_mismatch`, `robot.missions_unsupported`, `robot.capabilities_unknown` (warning), `defaults.*`.

## ControlService

| RPC | Permission | Notes |
|---|---|---|
| `AcquireLease` | `control.lease` | The robot must be ONLINE, enabled and have a control capability. A lease held by someone else returns `failed_precondition`. Calling again while holding it renews it |
| `RenewLease` | `control.lease` | Call every `renewIntervalMs` (about ttl/3) |
| `ReleaseLease` | `control.lease` | Idempotent |
| `RevokeLease` | `control.revoke` | `reason` required. Audited |
| `GetLease` | `robot.view` | |
| `SendSetpoint` | `control.command` | Fire and forget, 300 ms TTL, **never retried**. Out of range returns `invalid_argument` |
| `IssueCommand` | `control.command` + DRIVE (admin: STOP only) | Waits up to 3 s for the ACK, otherwise `EXPIRED`. Hazardous commands need `confirmed`. `requestId` deduplicates like `UploadMission`. `setOperatingMode`: IDLE / MISSION / AI (MANUAL is `invalid_argument`, it is chosen on the RC only). `missionStart` runs only while the robot reports MISSION. `setParameter`: one tuning parameter listed in `RobotState.parameters`, only while disarmed and within its range |
| `ListCommands` | `robot.view` | Discrete command history |
| `WatchControl` ⇶ | `robot.view` | Leases, CommandRecords, setpoints refused by the edge |

`CommandStatus`: `DENIED` (refused by the server), `SENT`, `ACCEPTED` (received by the edge), `APPLIED` (edge confirmed the effect), `REJECTED` (refused by the edge, see `rejectReason`), `FAILED`, `EXPIRED` (no ACK).

`RobotState.mode.operatingMode`: IDLE / MANUAL (RC switch, overrides every remote command) / MISSION / AI. `mode.rc`: RC channels (µs), `stale` after 1 s without RC_CHANNELS. `RobotState.parameters`: tuning parameters with their current value, label, unit and allowed range.

## UserService

| RPC | Permission | Notes |
|---|---|---|
| `ListUsers` | `user.manage` (admin) | Only accounts with a GCS role |
| `CreateUser` | `user.manage` | Member or viewer, password ≥ 12 characters set by the admin (no forced change), email required |
| `DeleteUser` | `user.manage` | Cannot delete an admin or yourself. The member's robots are quarantined, lose their owner and their key |
| `ResetPassword` | `user.manage` | The admin sets a new password directly |
| `RequestPasswordReset` | **no sign-in** | "Forgot password": records a request for an admin. Always answers the same way (does not reveal which accounts exist) |
| `ListPasswordResetRequests` | `user.manage` | Open requests (and the last 7 days with `includeDecided`) |
| `DecidePasswordReset` | `user.manage` | Approve: Keycloak emails a reset link (valid 1 hour). Reject: nothing changes. Deciding twice is `failed_precondition` |

## MediaService

| RPC | Permission | Notes |
|---|---|---|
| `ListCameras` | `media.view` | From the robot capabilities; availability from health |
| `OpenCameraSession` | `media.view` | Subscribe-only LiveKit JWT for one room/camera, 10-minute TTL, a fresh identity per session |

## AuditService / AlertService

| RPC | Permission | Notes |
|---|---|---|
| `ListAuditEntries` | `audit.view` | Filter by robot, actor, `actionPrefix` (e.g. `control.`), time range |
| `ListRobotEvents` | `robot.view` | Events emitted by robots (mission, safety, commands...) |
| `ListAlerts` | `alert.view` | `activeOnly` |
| `AcknowledgeAlert` | `alert.ack` | Alerts raised from events (`event.*`) close when acknowledged |
| `WatchAlerts` ⇶ | `alert.view` | |

Built-in alert rules: `battery.low` (< 25 %, clears > 30 %), `battery.critical` (< 10 %, clears > 15 %), `gps.invalid` (> 3 s), `control.watchdog_tripped`, `safety.estop`, `link.stale`, `link.offline`, `event.<code>` (robot events of ERROR or above).

⇶ = server streaming.

## Error codes

| Connect code | Meaning |
|---|---|
| `unauthenticated` | Missing or expired token: sign in again |
| `permission_denied` | The role or the robot access does not allow it |
| `not_found` | Missing, or not visible to you |
| `invalid_argument` | Bad input (the message says which field) |
| `failed_precondition` | Valid request, wrong state (robot offline, lease held by someone else, validation errors...) |
| `aborted` | Concurrent change (stale `expectedRevision`, another upload pending) |
| `resource_exhausted` | Rate limit: retry later |
| `unavailable` / `deadline_exceeded` | Transient: safe to retry with the same `requestId` |

## Stream credentials and history metadata (2026-11-25)

WatchFleet, WatchTelemetry, WatchControl and WatchAlerts stop at verified JWT expiry with `unauthenticated`; clients must obtain a valid token before reconnecting. Repeated authentication failure or permission denial must terminate the reconnect attempt instead of looping. Robot visibility is checked against the current local registry at subscription and delivery. WatchControl closes with `not_found` after losing visibility; multi-robot streams retain permitted robots and filter revoked ones. Fleet emits `removedRobotId` for lost visibility. Registry propagation and already-in-flight transport limits are documented in [SECURITY.md](SECURITY.md).

`GetStateHistory` returns additive HistorySample metadata: `batteryAvailability` (field 11), `quality` (field 12), `simulated` (field 13). Battery values require AVAILABLE and known quality; available zero is a valid 0% reading. Unspecified metadata, including migrated legacy rows, means unknown rather than measured zero. `simulated=false` alone does not establish measured provenance. Consumers should display missing values as N/A and preserve chart gaps. Both Go/TypeScript bindings are regenerated; storage migration is `telemetry/migrations/0002_sample_metadata.sql`, verified in isolation but not applied to the running dev database by this work.

## Robot capability contract (Phase D)

Fleet GetRobot/ListRobots/WatchFleet already carry `identity` and `capabilities`; no new RPC is added. Announcements must provide an explicit valid CapabilitySet. Missing support is unknown; explicit empty sets permit observation, not inferred controls. Invalid/duplicate declarations are rejected before replacing the accepted registry. Positive unknown enum extensions are retained but never grant known actions.

AcquireLease rejects invalid/unavailable contracts. SendSetpoint checks current declared frame/limits. IssueCommand checks current support, and SET_MODE must name a declared mode; STOP retains its existing permission/access checks and capability/lease exception. Robot-targeted mission validation/upload requires explicit mission support, item kinds, count and geofence support. Generic drafts without a robot remain validatable against vehicle defaults. See [ROBOT_CONTRACT.md](ROBOT_CONTRACT.md) for exact semantics and compatibility limits.

## Modular configuration (Phase E)

Five additive FleetService RPCs: GetRobotConfiguration, ValidateRobotConfiguration, SaveRobotConfiguration, ListRobotConfigurationRevisions, RestoreRobotConfiguration. The contract is configuration.proto. Read/validate require robot.view and visibility; save/restore require robot.create and member ownership, rechecked in the DB transaction. Admin or DRIVE sharing does not grant editing.

Documents require schemaVersion=1 and contain optional typed telemetry, mission-default and camera modules. Revisions begin at 1; latest read with no saved document returns revision 0. Saves use expectedRevision CAS; conflicts return aborted. Restore appends a new revision, preserving history and checking current capabilities. History pagination uses pageSize (default20/max50), exclusive beforeRevision and nextBeforeRevision. Stored documents now supply GCS preferences after selection/save/restore/reload: selected telemetry request rate/history, new mission defaults and camera defaults. They never activate Edge settings or automatically publish/upload/start a mission. See [MODULAR_CONFIGURATION.md](MODULAR_CONFIGURATION.md) for fields, bounds, permissions and migration 0005.


## Web-selected modes and manual RC authority (source correction, 2026-11-26)

Robots declaring `capabilities.operatingModePolicy=OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE` accept web `IssueCommand.setOperatingMode` MANUAL/MISSION/AI independently of RC power/channel values. MANUAL does not mean RC-only. Manual requests still require the existing confirmation/permission/lease contract; selection never arms or starts a waypoint mission. Legacy robots do not gain MANUAL support from an API mapper accepting its enum.

For that policy, `SendSetpoint` requires current MANUAL plus fresh `mode.rc.linkState=RC_LINK_STATE_OFF`/`linkStateFresh=true`, checked against Control's local telemetry view and again by Edge. RC ON/unknown/stale, Mission and AI reject manual input before publish. `linkStateAgeMs` plus elapsed state age must be under the evidence timeout. Channel values and `RcState.present` are separate diagnostic data and never imply RC OFF. Unknown nonzero authority policies reject velocity. See [MANUAL_AUTHORITY.md](MANUAL_AUTHORITY.md) for source/firmware compatibility and verification limits. This correction is not deployed/flashed by updating the API documentation.

### Authenticated Manual candidate — 2026-11-26

For `WEB_RC_EXCLUSIVE`, `VelocitySetpoint` additionally requires canonical nonzero `input_session_id`, `input_begin`/`input_end`, captured `authority_epoch`, increasing `input_sequence` and original `input_expires_at_unix_ns`. END must be zero. These fields are carried unchanged through the command envelope; missing/expired/replayed input fails closed. `AcquireLeaseResponse` and `RenewLeaseResponse.server_time_unix_ns` provide the server clock anchor used at monotonic response receipt, avoiding browser wall-clock assumptions. Control bounds envelope expiry to the original sample expiry; Edge/firmware cannot refresh it at delivery.

`ControlStatus.manual_authority_epoch` is an authenticated receiver-derived epoch exposed through telemetry. A fresh explicit input Enable captures it; restored streams/lease/RC evidence do not rebind an interrupted drive session. Normal ARM/DISARM is an explicitly declared `manual-v2` capability using the existing confirmed command API and PX4 checks. Neutral manual-source availability is distinct from drive authority. See [candidate evidence and compatibility](reports/2026-11-26-manual-authority-candidate.md); the candidate is not deployed/flashed by this documentation.
