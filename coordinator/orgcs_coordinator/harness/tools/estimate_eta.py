from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
from ..geo import eta, resolve_target


def run(st, args):
    r = st.robots[args['robot_id']]
    t = resolve_target(st, args['target'])
    e = eta(st, r, t['lat'], t['lon'])
    if e is None:
        raise ToolError('no_position', f"{r['robot_id']} has no position")
    return dict(robot_id=r['robot_id'], target=t['id'], distance_m=round(e[0], 1), speed_mps=st.cfg.speeds.get(r['vehicle_type'], 1.0), eta_s=round(e[1], 1))


TOOL = Tool('estimate_eta', 'Distance and travel time from a robot to a target.', {'type': 'object',
            'required': ['robot_id', 'target'], 'properties': {'robot_id': {'type': 'string'}, 'target': {'type': 'string'}}},
            READ, run, phrases=dict(
                vi=['{ROBOT} tới {TARGET} mất bao lâu', 'bao lâu {ROBOT} đến {TARGET}', 'ETA của {ROBOT} tới {TARGET}'],
                en=['how long for {ROBOT} to reach {TARGET}', 'ETA of {ROBOT} to {TARGET}', '{ROBOT} to {TARGET} how long'],
                ko=['{ROBOT} {TARGET}까지 얼마나 걸려', '{ROBOT} {TARGET} ETA']))
