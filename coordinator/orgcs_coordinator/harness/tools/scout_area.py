from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
AREA = {'type': 'array', 'minItems': 3, 'items': {'type': 'array', 'minItems': 2, 'items': {'type': 'number'}}}


def run(st, args):
    return dict(robot_id=args['robot_id'], args=dict(area=args['area']))


TOOL = Tool('scout_area', 'UAV scouts an area (proposal).', {'type': 'object', 'required': ['robot_id', 'area'],
            'properties': {'robot_id': {'type': 'string'}, 'area': AREA}}, PROPOSE, run, types=('uav',), motion=True,
            phrases=dict(
    vi=['{ROBOT} quét {AREA}', '{ROBOT} trinh sát {AREA}', 'cho {ROBOT} bay quét {AREA}', 'trinh sát {AREA}'],
    en=['{ROBOT} scout {AREA}', 'send {ROBOT} to search {AREA}', '{ROBOT} sweep {AREA}', 'scout {AREA}'],
    ko=['{ROBOT} {AREA} 정찰해', '{ROBOT} {AREA} 수색해줘', '{AREA} 정찰']))
