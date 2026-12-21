from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    t = resolve_target(st, args['target'])
    r = float(args.get('radius_m') or 40.0)
    if not 5.0 <= r <= 500.0:
        raise ToolError('bad_args', 'radius_m must be 5..500')
    return dict(robot_id=args['robot_id'], args=dict(target=args['target'], radius_m=r, path=spiral(t['lat'], t['lon'], r, max(5.0, r / 5))))


TOOL = Tool('spiral_search', 'UAV flies an expanding square spiral around a last-known position (proposal).', {'type': 'object', 'required': ['robot_id', 'target'], 'properties': {'robot_id': {'type': 'string'}, 'target': {'type': 'string'}, 'radius_m': {'type': 'number'}}},
            PROPOSE, run, types=('uav',), motion=True, phrases=dict(vi=['{ROBOT} tìm kiếm xoắn ốc quanh {TARGET}', 'cho {ROBOT} lượn xoắn ốc tìm quanh {TARGET}'], en=['{ROBOT} spiral search around {TARGET}', '{ROBOT} do an expanding search from {TARGET}'], ko=['{ROBOT} {TARGET} 주변 나선형 수색', '{ROBOT} {TARGET}에서 확장 수색']))
