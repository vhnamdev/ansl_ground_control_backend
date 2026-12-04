# Enrolling a robot

First time connecting a PX4 UGV: see [FIRST_PX4_UGV.md](FIRST_PX4_UGV.md).

## One-time code (recommended)

After an owner registers the robot, call `FleetService.CreateEnrollmentCode` and run this on the robot within ten minutes:

```bash
sudo orgcs-edge enroll --server https://<GCS> --code XXXX-XXXX
```

Before creating a code, configure the addresses robots can actually reach:

```bash
# .env on the server; comma-separated LAN/Tailscale addresses are allowed
ORGCS_ROBOT_NATS_URLS=tls://100.x.y.z:4222,tls://192.168.0.15:4222
# Optional; defaults to ORGCS_NATS_CA_FILE
ORGCS_ROBOT_NATS_CA_FILE=
```

`ORGCS_NATS_URL` remains the backend service's own connection address and is never returned to a robot. Production robot-facing URLs must use `tls://`. If no robot-facing URL is configured, creating a code fails before anything is issued.

The code is single-use; creating another code invalidates the previous one. The edge command generates the NATS nkey locally, sends only its public key, and writes `/etc/orgcs/{edge.env,<robot-id>.nk,nats-ca.pem}`. The seed is mode `0600`, is never printed, and is not overwritten unless `--force` is supplied. An existing `edge.env` keeps all adapter, MAVLink, control, and other settings; enrollment updates only the robot ID and NATS variables. Enrollment is refused while the robot is disabled/quarantined.

The owner-authenticated `CreateEnrollmentCode` call and the anonymous `EnrollmentService.Enroll` call are both audited. The public call is protected by the API's per-IP rate limiter and returns the same error for invalid, expired, used, disabled, or otherwise unusable codes.

## 1–3. One-command enrollment (dev and lab)

```bash
make certs   # once: private CA + NATS certificate. Set ORGCS_TLS_SANS=IP:<GCS-IP> in .env first
# Run it as the MEMBER who will own the robot (admins cannot register robots)
ORGCS_USER=<member> ORGCS_PASSWORD=<password> \
scripts/enroll-robot.sh ugv-201 --vehicle ugv --name "UGV 201 (PX4)" --site lab-a \
  --model px4-rover --tags px4 --nats-url tls://<GCS-IP>:4222 --mavlink serial:///dev/ttyACM0
```

This existing server-side script and `FleetService.SetRobotKey` remain supported for operators who need the legacy provisioning workflow.

What the script does:

1. Calls `FleetService.RegisterRobot` with the member's token (audited): **whoever registers the robot owns it**. If the robot already exists (and you own it) it only rotates the key. The token comes from `ORGCS_TOKEN`, or from a Keycloak login with `ORGCS_USER` / `ORGCS_PASSWORD`.
2. Generates an **nkey** (`orgcs-edge keygen`) and calls `FleetService.SetRobotKey`: the server **stores only the public key** (table `fleet.robot_keys`).
3. Touches no NATS configuration and reloads nothing: NATS asks the fleet service through **auth callout** whenever the robot connects. Fleet admits it only if the key is registered, the robot is enabled (not quarantined) and has an owner, and then issues a JWT limited to `robot.<id>.*`.

Robot that already has a key (for example moving ugv-201 off the old setup): `--existing-key U...` registers that key, removes the robot's line from `deploy/nats/robots.local` and reloads NATS. The old connection drops and the robot reconnects through the callout; nothing changes on the robot.

`--auth password` (old way, only for people with access to the server): a static NATS user in `deploy/nats/robots.local`; the server stores only a bcrypt hash.

4. Writes a configuration bundle to `deploy/robots/` (mode 600, gitignored):
   - `<id>.env`: edge agent configuration;
   - `<id>.nk`: the seed, **the only copy**;
   - `nats-ca.pem`: CA the robot uses to verify the server.

   The script prints the `scp` + `install` commands into `/etc/orgcs/`. Delete `<id>.nk` from the GCS after copying it.

`robotId` must match `^[a-z0-9][a-z0-9-]{1,62}$`, cannot change after creation, and must not clash with a simulated robot ID. Fleet **ignores announces from unregistered robots** (audited as `fleet.announce` DENIED), from robots announcing the wrong `vehicle_type`, and from URP-incompatible robots.

The robot's NATS identity may publish only `robot.<id>.>` (except the control subjects) and subscribe only to its own control, mission and inbox subjects.

Running the agent on the robot:

```bash
set -a; source /etc/orgcs/edge.env; set +a; orgcs-edge run
```

Credentials go through environment variables or files only (`ORGCS_NATS_NKEY_FILE`, `ORGCS_NATS_CA_FILE`), never flags, so they do not show up in `ps`. A `tls://` URL enforces TLS. Several URLs can be comma-separated (for example LAN and Tailscale). The agent dials out, so no inbound port is opened on the robot. `--adapter` is mandatory: a missing configuration stops the agent instead of silently running the simulator.

> The `mavlink` (PX4) adapter is telemetry-only unless `ORGCS_EDGE_MAVLINK_CONTROL=mission` is set (see [FIRST_PX4_UGV.md](FIRST_PX4_UGV.md) and the hazard analysis). The `ros2` adapter is still a skeleton.

## 4. Checks

- `FleetService.GetRobot`: `connectivity = ONLINE`, with `identity` and `capabilities`.
- NATS: `curl localhost:8222/connz?auth=1` lists a connection named `orgcs-edge/<id>`.

## 5. Quarantine and revocation

```bash
scripts/revoke-robot.sh ugv-201 "reason"
```

1. `FleetService.SetRobotEnabled{enabled:false, reason}`: leases, commands (except STOP) and uploads are refused. A robot using an API-registered key is **disconnected at once** (system account `$SYS.REQ.SERVER.<id>.KICK`) and the callout refuses it when it reconnects.
2. Revoking the key for good: `FleetService.RevokeRobotKey{robot_id, reason}` (owner or admin): the connection drops within a few hundred ms and reconnecting gets `authorization violation`. Old-style robots (robots.local): delete the line and reload NATS.
3. If someone is driving the robot, also call `ControlService.RevokeLease`.

When the owner's account is deleted, the robot is quarantined, loses its owner, **its key is deleted** and its connection is dropped: whoever holds the seed cannot get back in, even after an admin transfers the robot to another member (the new owner registers a new key). Robot JWTs expire after 1 hour, which is the upper bound if a kick fails (HAZARD_ANALYSIS H7).
