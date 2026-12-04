# Runbook: first connection of a PX4 UGV

Goal: the vehicle shows up on the GCS with position, heading, mode, arm state and battery. Start **telemetry-only**: the `mavlink` adapter refuses every command until mission control is enabled on purpose (§11). See the [HAZARD_ANALYSIS](../safety/HAZARD_ANALYSIS.md).

Default setup: the Pixhawk is plugged by USB into the machine running the edge agent. The robot ID is `ugv-201` and it is already enrolled.

## 0. Safety (mandatory, before powering up)

- [ ] A safety pilot holds the RC and has tried the kill switch.
- [ ] First session: **wheels off the ground** or motors disconnected. Vehicle disarmed.
- [ ] Everybody knows that **STOP on the web is not an E-stop**.
- [ ] The USB cable is routed away from the wheels.

## 1. Prepare the machine (once)

```bash
sudo usermod -aG dialout $USER     # permission to open /dev/ttyACM0; then LOG OUT and back in
groups | grep dialout              # check
make up                            # stack running (if not already)
make build                         # builds backend/bin/orgcs-edge
```

To change the vehicle's ID or name, enroll again as its owner (this also rotates the key):

```bash
ORGCS_USER=member1 ORGCS_PASSWORD=... \
scripts/enroll-robot.sh ugv-201 --vehicle ugv --name "UGV 201 (PX4)" --model px4-rover --mavlink serial:///dev/ttyACM0
```

## 2. Plug in the Pixhawk

```bash
ls -l /dev/serial/by-id/          # look for ...PX4... or ...Pixhawk... -> ../../ttyACM0
```

- **Close QGroundControl** if it holds the port. Only one program can open a serial port (see §7 to run both).
- Over a telemetry radio (SiK): the port is `/dev/ttyUSB0` at 57600 baud. Set `ORGCS_EDGE_MAVLINK_ENDPOINT='serial:///dev/ttyUSB0:57600'` in the env file.

## 3. Run the edge agent

```bash
set -a; source deploy/robots/ugv-201.env; set +a
backend/bin/orgcs-edge run
```

Expected log within a few seconds:

```
listening to autopilot (telemetry only)  endpoint=serial:///dev/ttyACM0
mavlink channel open
autopilot found  system_id=1 type=MAV_TYPE_GROUND_ROVER autopilot=MAV_AUTOPILOT_PX4
```

## 4. Check on the GCS

In the web UI: `UGV 201 (PX4)` online, **without** the SIM tag. Or through the API:

```bash
T=$(curl -fsS localhost:8180/realms/orgcs/protocol/openid-connect/token -d grant_type=password \
  -d client_id=orgcs-web -d username=member1 -d password=dev-password | python3 -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
curl -s -X POST localhost:8080/orgcs.api.v1.TelemetryService/GetLatestStates -H "Authorization: Bearer $T" \
  -H 'Content-Type: application/json' -d '{"robotIds":["ugv-201"]}' | python3 -m json.tool | head -60
```

| Field | Expected |
|---|---|
| `freshness` | `FRESHNESS_FRESH` |
| `mode.mode` | The mode set on the RC/QGC: `MANUAL`, `HOLD` (=AUTO.LOITER), `AUTO` (=AUTO.MISSION), `RTL`, `POSCTL`… |
| `positionValid` | `true` outdoors with a 3D fix. Indoors it is `false`, which is **correct** |
| `battery.percent` | Matches QGC. Missing means PX4 has no battery monitor configured |

## 5. Tests (record the results in HAZARD_ANALYSIS §6)

| # | Action | Expected |
|---|---|---|
| T1 | Change mode on the RC | `mode` changes within 1 s, `mode.changed` event |
| T2 | Arm on the RC (wheels up), then disarm | `armed` true/false, `armed` and `disarmed` events. `control.source` = `LOCAL` when armed in MANUAL |
| T3 | Unplug the USB | Within 3 s: `autopilot.link_lost`, robot goes `STALE`, adapter health `healthy=false` |
| T4 | Plug it back | The agent reopens the port by itself, `autopilot.link_restored`, back to `FRESH` |
| T5 | Press STOP on the web (telemetry-only mode) | `REJECTED`, reason "telemetry-only". The vehicle receives nothing |
| T6 | Try to take a lease (telemetry-only mode) | Refused: `robot declares no control capabilities` |

If T3/T4 do not reconnect after replugging (the port becomes `ttyACM1`), use the stable path `serial:///dev/serial/by-id/<name>` in the env file.

## 6. Heading and position check (outdoors, with GPS)

| # | Action | Expected |
|---|---|---|
| T7 | Point the nose north (phone compass) | `headingDeg` ≈ 0 (± a few degrees); the map marker's heading wedge points up |
| T8 | Point it east | ≈ 90 |
| T9 | Push the vehicle forward a few meters (disarmed) | The position moves the right way; `linearVelocityBodyMps.x` > 0, `y` ≈ 0 |
| T10 | Compare with QGroundControl (§7) | Lat/lon equal to about 1e-6, same heading |

A 90° or 180° error means a frame bug (hazard H5). Stop, keep the logs and report it.

**When the robot cannot reach the GCS** (outdoors, other network): run on the vehicle's computer

```bash
~/orgcs/field-probe.sh        # copied from scripts/field-probe.sh
```

The script pauses the `orgcs-edge` service (asks for the sudo password), runs the same `mavlink` adapter read-only through `orgcs-edge probe`, prints the state every second and lets you type markers (`t7 north`, `t8 east`, `t9 start`…). Type `q` to finish: the service starts again and everything is packed into `~/orgcs/field-<time>.tar.gz` (`raw.jsonl` is PX4's raw MAVLink, `state.jsonl` the converted RobotState, `events.jsonl`, `marks.tsv`). Send that file for analysis.

## 7. Running next to QGroundControl

Install [mavlink-router](https://github.com/mavlink-router/mavlink-router) and let it own the serial port and fan it out over UDP:

```bash
mavlink-routerd -e 127.0.0.1:14550 -e 127.0.0.1:14551 /dev/ttyACM0:57600
# edge:  ORGCS_EDGE_MAVLINK_ENDPOINT='udp://:14550'
# QGC:   add a UDP link on port 14551
```

## 8. Edge agent on the vehicle's computer (NUC, Jetson, RPi…)

```bash
cd backend && GOOS=linux GOARCH=arm64 go build -o bin/orgcs-edge-arm64 ./cmd/orgcs-edge   # ARM boards
```

The GCS opens 4222/tcp to the robots' network; the robot dials out, so no port is opened on the robot.

Install it as a service so it starts with the robot ([`deploy/edge/orgcs-edge.service`](../../deploy/edge/orgcs-edge.service), change `User=` if the login is not `ansl`). An x86_64 NUC uses `backend/bin/orgcs-edge` directly:

```bash
# configuration bundle from enroll-robot.sh: <id>.env, <id>.nk, nats-ca.pem (the script prints the install commands)
scp backend/bin/orgcs-edge deploy/robots/ugv-201.env deploy/edge/orgcs-edge.service <robot>:
ssh <robot>
sudo install -m 755 orgcs-edge /usr/local/bin/orgcs-edge
sudo install -d -m 750 -o root -g $USER /etc/orgcs
sudo install -m 640 -o root -g $USER ugv-201.env /etc/orgcs/edge.env && rm ugv-201.env
sudo install -m 644 orgcs-edge.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now orgcs-edge
journalctl -u orgcs-edge -f
```

The service runs with `Nice=10`, low CPU/IO weight and a read-only system, so it does not compete with the robot's own control stack. To change the port or settings edit `/etc/orgcs/edge.env` and `sudo systemctl restart orgcs-edge`. To update the binary, `install` it again and restart.

ugv-201 notes:
- **Pixhawk over USB** (since 2026-11-20): `ORGCS_EDGE_MAVLINK_ENDPOINT='serial:///dev/serial/by-id/usb-Auterion_PX4_FMU_v6X.x_0-if00'`. PX4 only starts MAVLink on USB after it receives MAVLink, so on this port the adapter sends a 1 Hz HEARTBEAT announcing itself as an onboard computer. It is the only frame sent in telemetry-only mode, not a GCS heartbeat (HAZARD_ANALYSIS H3). `ORGCS_EDGE_MAVLINK_HEARTBEAT=auto|on|off`: `auto` (default) turns it on only for the autopilot's USB port. If another program needs the same USB port, move to `mavlink-router` (§7).
- **Do not use the FTDI FT232R port** (`/dev/ttyUSB0`): it is the CA/docking stack's own UART.
- **NATS**: nkey through auth callout + TLS, files in `/etc/orgcs/{edge.env, ugv-201.nk, nats-ca.pem}`. Outdoors on 4G the NUC reaches the GCS through Tailscale (`ORGCS_NATS_URL='tls://<GCS-Tailscale-IP>:4222'`); in the lab several URLs can be listed, comma-separated.
- **Wi-Fi**: the lab network has a higher autoconnect priority than the phone hotspot, so the NUC switches by itself when it comes back inside.

## 9. Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `permission denied /dev/ttyACM0` | Not in the `dialout` group, or not logged in again (§1) |
| `fatal: --adapter ... is required` | The env file was not `source`d in this shell |
| No `autopilot found` | Wrong port, QGC holds it, or wrong baud on a radio. On USB, PX4 must have MAVLink on USB enabled (it is by default) |
| `serial channel open but no MAVLink frames; reopening` | The Pixhawk stopped talking. Unplug and replug the USB cable (a battery power cycle may not reset a Pixhawk powered over USB) |
| `nats: authorization violation` | Key revoked or replaced. Enroll again |
| `autopilot.vehicle_mismatch` event | The PX4 airframe is not a rover. Check `SYS_AUTOSTART` |
| `autopilot.unexpected` event | Not PX4 (e.g. ArduPilot): mode names will be wrong, a dedicated adapter is needed |
| Robot online but no position | Indoors or no 3D fix yet. Correct behavior. Few satellites outdoors: keep the phone hotspot and the NUC away from the GPS antenna |

## 10. Shutting down

`Ctrl-C` the agent: the robot goes STALE, then OFFLINE. Record T1–T10 in [HAZARD_ANALYSIS §6](../safety/HAZARD_ANALYSIS.md#6-test-log). Revoke when needed:

```bash
scripts/revoke-robot.sh ugv-201 "reason"
```

## 11. Mission control (8b)

**Off by default** (telemetry only). Turn it on only after reading HAZARD_ANALYSIS §4.1, with the operator next to the vehicle holding the RC, following checklist §5.1.

On the NUC (`/etc/orgcs/edge.env`):

```bash
ORGCS_EDGE_MAVLINK_CONTROL='mission'
# RC switch position that means MANUAL (measure it on the vehicle first, HAZARD_ANALYSIS §5.1).
# ugv-201: three-position selector on CH7/CH8, manual = CH7 high + CH8 low.
ORGCS_EDGE_RC_MANUAL='ch7>1700&&ch8<1300'
# Optional: let the RC select every mode instead of the web
# ORGCS_EDGE_RC_MISSION='ch7<1300&&ch8>1700'
# ORGCS_EDGE_RC_AI='ch7<1300&&ch8<1300'
```

```bash
sudo systemctl restart orgcs-edge
journalctl -u orgcs-edge -n 20   # must show: "PX4 CONTROL ENABLED ... mavlink_control=mission"
```

With only the MANUAL rule set, **Mission and AI are chosen on the web** (mode bar) and the RC manual position takes the vehicle back at any time. Flow on the Missions page: place waypoints → **Upload** → (optional) adjust Speed / Turn gain while disarmed → arm with the RC → **Start mission**. The page takes control and switches to Mission mode by itself.

If the RC selector rules for Mission/AI are set instead, the web cannot change the mode and the RC switch position decides.

Note: PX4 maps the RC switch to its own flight modes too. In web-selected mode, do not move the switch to the old Mission position (or remap that position to Hold in QGroundControl → Flight Modes), since PX4 would enter AUTO by itself.

**Turning it off (rollback)**: set `ORGCS_EDGE_MAVLINK_CONTROL='off'` (or delete the line) and `sudo systemctl restart orgcs-edge`. A mission already on PX4 stays there, but the GCS sends nothing more. Use QGroundControl to clear it.

While driving, the most reliable stop is always the **RC** (switch to manual or the kill switch). STOP/Pause on the web only moves PX4 to LOITER while PX4 is in AUTO and the RC is not in manual.

## 12. Camera

See [CAMERAS.md](CAMERAS.md#real-robots-without-the-plugin-orgcs-camera-ugv-201): the NUC publishes its USB camera with `orgcs-camera`, and the web shows it in the robot panel and in a corner of the full-screen map.
