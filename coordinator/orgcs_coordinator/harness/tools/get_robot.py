from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
from .get_team import KEYS


def run(st, args):
    return {k: st.robots[args['robot_id']][k] for k in KEYS + ('capabilities',)}


TOOL = Tool('get_robot', 'Detailed state of one robot.', {'type': 'object', 'required': ['robot_id'],
            'properties': {'robot_id': {'type': 'string'}}}, READ, run, phrases=dict(
                vi=['trạng thái {ROBOT}', '{ROBOT} đang làm gì', '{ROBOT} còn bao nhiêu pin'],
                en=['status of {ROBOT}', 'what is {ROBOT} doing', 'battery of {ROBOT}'],
                ko=['{ROBOT} 상태', '{ROBOT} 뭐 하고 있어', '{ROBOT} 배터리']))
