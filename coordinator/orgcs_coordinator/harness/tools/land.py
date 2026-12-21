from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    return dict(robot_id=args['robot_id'], args={})


TOOL = Tool('land', 'UAV lands where it is (proposal).', {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}}},
            PROPOSE, run, types=('uav',), phrases=dict(vi=['{ROBOT} hạ cánh', 'cho {ROBOT} đáp xuống'], en=['{ROBOT} land', 'bring {ROBOT} down'], ko=['{ROBOT} 착륙해', '{ROBOT} 내려']))
