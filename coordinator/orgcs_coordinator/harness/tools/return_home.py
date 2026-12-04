from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401


def run(st, args):
    return dict(robot_id=args['robot_id'], args={})


TOOL = Tool('return_home', 'Robot returns to its start point (proposal).', {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}}},
            PROPOSE, run, phrases=dict(vi=['{ROBOT} về nhà', 'cho {ROBOT} quay về điểm xuất phát', '{ROBOT} trở về'], en=['{ROBOT} return home', 'send {ROBOT} back to base', '{ROBOT} come back'], ko=['{ROBOT} 복귀해', '{ROBOT} 귀환', '{ROBOT} 집으로 돌아와']))
