"""Request snapshot the tools read (the coordinator never calls back into the platform)."""
from .registry import GROUND  # noqa: F401

DEFAULTS = dict(online=False, lat=None, lon=None, battery_pct=None, mode='', armed=False, mission_state='',
                capabilities=[])


def _num(v):
    return isinstance(v, (int, float)) and not isinstance(v, bool)


class State:
    def __init__(self, team, req_state, area, cfg, lang='en'):
        """team: [{robot_id, vehicle_type, role}] (membership); req_state: {robots, detections, area}. ValueError if malformed."""
        req_state = req_state or {}
        self.cfg, self.lang = cfg, lang
        by = {}
        for r in req_state.get('robots') or []:
            if not isinstance(r, dict) or not isinstance(r.get('robot_id'), str):
                raise ValueError('state.robots entries need robot_id')
            for k in ('lat', 'lon', 'battery_pct'):
                if r.get(k) is not None and not _num(r[k]):
                    raise ValueError(f'state.robots.{k} must be a number')
            by[r['robot_id']] = r
        self.robots = {}
        for t in team:
            r = dict(DEFAULTS, robot_id=t['robot_id'], vehicle_type=t['vehicle_type'], role=t.get('role', ''))
            s = by.get(t['robot_id'])
            if s:
                r.update({k: s[k] for k in DEFAULTS if k in s})
            r['online'] = bool(r['online'])
            r['capabilities'] = list(r['capabilities'] or [])
            self.robots[r['robot_id']] = r
        self.detections = list(req_state.get('detections') or [])
        if not all(isinstance(d, dict) and 'id' in d and _num(d.get('lat')) and _num(d.get('lon')) for d in self.detections):
            raise ValueError('detections need id, lat, lon')
        self.area = area or []

    def public(self, rid):
        return dict(self.robots[rid])
