from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401


def run(st, args):
    return dict(robot_id=args.get('robot_id', 'all'), args={})


TOOL = Tool('stop', 'Stop one robot or the whole team immediately (never waits for confirmation).', {'type': 'object',
            'properties': {'robot_id': {'type': 'string'}}}, STOP, run, phrases=dict(
    vi=['dừng', 'dừng lại', 'dừng {ROBOT}', 'dừng tất cả'], en=['stop', 'stop all', 'halt {ROBOT}', 'stop everything'],
    ko=['멈춰', '{ROBOT} 정지', '전체 정지']))
