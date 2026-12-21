from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    return dict(robot_id=args['robot_id'], args={})


TOOL = Tool('takeoff', 'UAV takes off and hovers (proposal).', {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}}},
            PROPOSE, run, types=('uav',), motion=True, phrases=dict(vi=['{ROBOT} cất cánh', 'cho {ROBOT} bay lên'], en=['{ROBOT} take off', 'launch {ROBOT}'], ko=['{ROBOT} 이륙해', '{ROBOT} 띄워']))
