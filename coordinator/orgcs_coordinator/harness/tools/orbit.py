from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    t = resolve_target(st, args['target'])
    r = float(args.get('radius_m') or (15.0 if st.robots[args['robot_id']]['vehicle_type'] == 'uav' else 4.0))
    if not 1.0 <= r <= 200.0:
        raise ToolError('bad_args', 'radius_m must be 1..200')
    return dict(robot_id=args['robot_id'], args=dict(target=args['target'], radius_m=r, path=orbit(t['lat'], t['lon'], r)))


TOOL = Tool('orbit', 'Robot circles a detection or point to watch it from all sides (proposal).', {'type': 'object', 'required': ['robot_id', 'target'], 'properties': {'robot_id': {'type': 'string'}, 'target': {'type': 'string'}, 'radius_m': {'type': 'number'}}},
            PROPOSE, run, motion=True, phrases=dict(vi=['{ROBOT} bay vòng quanh {TARGET}', 'cho {ROBOT} quan sát quanh {TARGET}'], en=['{ROBOT} orbit {TARGET}', '{ROBOT} circle around {TARGET}'], ko=['{ROBOT} {TARGET} 주위를 선회해', '{ROBOT} {TARGET} 주변을 돌아']))
