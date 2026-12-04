from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401


def run(st, args):
    return dict(robot_id=args['robot_id'], args={})


TOOL = Tool('hold', 'Robot holds position (proposal).', {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}}},
            PROPOSE, run, phrases=dict(vi=['{ROBOT} giữ vị trí', 'cho {ROBOT} dừng yên', '{ROBOT} treo tại chỗ'], en=['{ROBOT} hold position', 'have {ROBOT} hover', '{ROBOT} stay put'], ko=['{ROBOT} 제자리 대기', '{ROBOT} 호버링해', '{ROBOT} 대기해']))
