from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    # Only a paused mission can be resumed: never start a robot moving from a misheard word.
    if st.robots[args['robot_id']]['mission_state'] != 'paused':
        raise ToolError('not_paused', f"{args['robot_id']}: no paused mission to resume")
    return dict(robot_id=args['robot_id'], args={})


TOOL = Tool('resume_mission', 'Robot resumes its paused mission (proposal).', {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}}},
            PROPOSE, run, motion=True, phrases=dict(vi=['{ROBOT} tiếp tục nhiệm vụ', 'cho {ROBOT} chạy tiếp'], en=['{ROBOT} resume the mission', 'resume {ROBOT}'], ko=['{ROBOT} 임무 재개', '{ROBOT} 계속 진행해']))
