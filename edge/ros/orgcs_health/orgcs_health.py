#!/usr/bin/env python3
"""NUC self-checks for the edge health report (adapter "robot_checks"). Stdlib only, read-only.

Every PERIOD s: LiDAR link, SLAM heartbeat, the robot services, the Pixhawk USB and the collision-avoidance
serial link (FTDI present, bridge serial OPEN and frames arriving from the autopilot). Sends "OCK1"+JSON to the edge.
"""
import glob
import json
import os
import re
import socket
import subprocess
import time

DEST = (os.environ.get('ORGCS_HEALTH_HOST', '127.0.0.1'), int(os.environ.get('ORGCS_HEALTH_PORT', '47809')))
IFACE = os.environ.get('ORGCS_HEALTH_LIDAR_IFACE', 'eno1')
PERIOD = 2.0
UNITS = {'slam': 'orgcs-fastlio', 'local_map': 'orgcs-local-map', 'nav': 'orgcs-nav',
         'ca': 'nuc-reactive-ca', 'ca_bridge': 'ca-serial-bridge'}
BRIDGE = re.compile(r'serial=(\w+) tx=(\d+) err=\d+ pf_rx=(\d+)')


def bridge_line(text):
    """Last 'serial=X tx=N err=N pf_rx=N' in the bridge log -> (serial, tx, pf_rx) or None."""
    m = None
    for m in BRIDGE.finditer(text):
        pass
    return (m.group(1), int(m.group(2)), int(m.group(3))) if m else None


def ca_link(prev, now_line, ftdi):
    """-> (ok, msg). Needs the FTDI, an OPEN port and autopilot frames (pf_rx) still arriving."""
    if not ftdi:
        return False, 'FTDI not on USB (check cable/wires)'
    if now_line is None:
        return False, 'no bridge status'
    serial, _, rx = now_line
    if serial != 'OPEN':
        return False, f'serial {serial}'
    if prev is not None and rx <= prev[2]:
        return False, 'no frames from Pixhawk (TX/RX wires?)'
    return True, f'OPEN pf_rx={rx}'


def run(*cmd):
    try:
        return subprocess.run(cmd, capture_output=True, text=True, timeout=3).stdout
    except (OSError, subprocess.SubprocessError):
        return ''


def checks(prev):
    out = []
    try:
        up = open(f'/sys/class/net/{IFACE}/operstate').read().strip()
    except OSError:
        up = 'missing'
    out.append(dict(name='lidar', ok=up == 'up', msg=f'{IFACE} {up}'))
    try:
        age = time.time() - os.stat('/tmp/orgcs-slam-ok').st_mtime
        out.append(dict(name='slam_ok', ok=age < 3, msg=f'heartbeat {age:.0f} s ago'))
    except OSError:
        out.append(dict(name='slam_ok', ok=False, msg='no SLAM heartbeat'))
    states = run('systemctl', 'is-active', *UNITS.values()).split()
    for (name, unit), st in zip(UNITS.items(), states + ['unknown'] * len(UNITS)):
        out.append(dict(name=name, ok=st == 'active', msg=f'{unit} {st}'))
    px = glob.glob('/dev/serial/by-id/usb-Auterion*')
    out.append(dict(name='pixhawk', ok=bool(px), msg='USB ok' if px else 'Pixhawk not on USB'))
    line = bridge_line(run('journalctl', '-u', 'ca-serial-bridge', '--since', '-4s', '-o', 'cat', '--no-pager'))
    ok, msg = ca_link(prev, line, bool(glob.glob('/dev/serial/by-id/usb-FTDI*')))
    out.append(dict(name='ca_link', ok=ok, msg=msg))
    return out, line


def main():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    prev = None
    while True:
        out, line = checks(prev)
        prev = line or prev
        try:
            s.sendto(b'OCK1' + json.dumps(dict(checks=out)).encode(), DEST)
        except OSError:
            pass
        time.sleep(PERIOD)


if __name__ == '__main__':
    main()
