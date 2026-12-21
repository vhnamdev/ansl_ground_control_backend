from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    return dict(robot_id=args['robot_id'], args={})


TOOL = Tool('pause_mission', 'Robot pauses its running mission (proposal).', {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}}},
            PROPOSE, run, phrases=dict(vi=['{ROBOT} tạm dừng nhiệm vụ', 'cho {ROBOT} tạm dừng'], en=['{ROBOT} pause the mission', 'pause {ROBOT}'], ko=['{ROBOT} 임무 일시정지', '{ROBOT} 잠깐 멈춰']))
