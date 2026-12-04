"""Shared fixtures for the v2 tests."""
import json
import threading
import urllib.request

from orgcs_coordinator.config import Config
from orgcs_coordinator.harness import Harness, State
from orgcs_coordinator.interpreter import Interpreter
from orgcs_coordinator.server import serve

AREA = [[10.0, 106.0], [10.0, 106.01], [10.01, 106.01], [10.01, 106.0]]
TEAM = [dict(robot_id='uav-001', vehicle_type='uav', role='scout'),
        dict(robot_id='ugv-001', vehicle_type='ugv', role='supply'),
        dict(robot_id='qd-001', vehicle_type='quadruped', role='approach'),
        dict(robot_id='qd-002', vehicle_type='quadruped', role='approach')]


def robot(rid, vt, role, lat=10.0, lon=106.0, battery=80, online=True, **kw):
    return dict(robot_id=rid, vehicle_type=vt, role=role, online=online, lat=lat, lon=lon, battery_pct=battery,
                mode='mission', armed=True, mission_state='idle', capabilities=[], **kw)


def robots(**over):
    base = {'uav-001': robot('uav-001', 'uav', 'scout', 10.0, 106.0),
            'ugv-001': robot('ugv-001', 'ugv', 'supply', 10.001, 106.0),
            'qd-001': robot('qd-001', 'quadruped', 'approach', 10.002, 106.0),
            'qd-002': robot('qd-002', 'quadruped', 'approach', 10.0005, 106.001)}
    for k, v in over.items():
        base[k].update(v)
    return list(base.values())


DET = dict(id='det-1', lat=10.005, lon=106.005, label='person', confidence=.9)


def state(dets=(), **over):
    return dict(robots=robots(**over), detections=list(dets), area=AREA)


def harness(rs=None, dets=(), cfg=None, team=TEAM):
    cfg = cfg or Config()
    st = State(team, dict(robots=rs if rs is not None else robots(), detections=list(dets)), AREA, cfg, 'en')
    return Harness(st), st


class Server:
    def __init__(self, cfg=None, interp=None, stt=None):
        self.srv = serve(cfg or Config(addr='127.0.0.1:0'), interp or Interpreter(Config()), stt=stt)
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()
        self.base = 'http://127.0.0.1:%d' % self.srv.server_address[1]

    def post(self, path, obj, raw=None, headers=None):
        data = raw if raw is not None else json.dumps(obj).encode()
        req = urllib.request.Request(self.base + path, data, headers=headers or {})
        try:
            with urllib.request.urlopen(req) as r:
                return r.status, json.load(r)
        except urllib.error.HTTPError as e:
            return e.code, json.load(e)

    def close(self):
        self.srv.shutdown()
