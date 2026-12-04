from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
from ..geo import eta, resolve_target


def run(st, args):
    t = resolve_target(st, args['target'])
    types = args.get('types')
    rows = []
    for r in st.robots.values():
        e = eta(st, r, t['lat'], t['lon'])
        if r['online'] and e and (not types or r['vehicle_type'] in types):
            rows.append(dict(robot_id=r['robot_id'], vehicle_type=r['vehicle_type'], distance_m=round(e[0], 1), eta_s=round(e[1], 1)))
    return dict(target=t['id'], ranking=sorted(rows, key=lambda x: x['eta_s']))


TOOL = Tool('nearest', 'Online robots ranked by ETA to a target (nearest first).', {'type': 'object', 'required': ['target'],
            'properties': {'target': {'type': 'string'}, 'types': {'type': 'array', 'items': {'type': 'string'}}}},
            READ, run, phrases=dict(
                vi=['xe nào gần {TARGET} nhất', 'robot nào gần {TARGET} nhất', 'ai gần {TARGET} nhất'],
                en=['which robot is nearest to {TARGET}', 'who is closest to {TARGET}', 'nearest robot to {TARGET}'],
                ko=['{TARGET}에서 가장 가까운 로봇은', '{TARGET} 제일 가까운 로봇 누구야']))
