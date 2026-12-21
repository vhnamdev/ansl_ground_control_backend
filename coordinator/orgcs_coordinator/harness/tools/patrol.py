from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    if not valid_area(args['area']):
        raise ToolError('bad_args', 'area must be [[lat, lon], ...] with at least 3 points')
    laps = int(args.get('laps') or 2)
    if not 1 <= laps <= 10:
        raise ToolError('bad_args', 'laps must be 1..10')
    return dict(robot_id=args['robot_id'], args=dict(laps=laps, path=args.get('path') or loop(args['area'], laps)))


TOOL = Tool('patrol', 'Robot patrols the area boundary for a number of laps (proposal).', {'type': 'object', 'required': ['robot_id', 'area'], 'properties': {'robot_id': {'type': 'string'}, 'area': {'type': 'array', 'items': {'type': 'array', 'items': {'type': 'number'}}}, 'laps': {'type': 'integer'}, 'path': {'type': 'array', 'items': {'type': 'array', 'items': {'type': 'number'}}}}},
            PROPOSE, run, motion=True, phrases=dict(vi=['{ROBOT} tuần tra quanh {AREA}', 'cho {ROBOT} đi tuần viền {AREA}'], en=['{ROBOT} patrol the edge of {AREA}', '{ROBOT} guard the perimeter of {AREA}'], ko=['{ROBOT} {AREA} 경계 순찰', '{ROBOT} {AREA} 둘레를 순찰해']))
