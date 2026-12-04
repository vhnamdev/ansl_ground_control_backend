from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
from .scout_area import AREA


def run(st, args):
    return dict(robot_id=args['robot_id'], args=dict(area=args['area']))


TOOL = Tool('survey_area', 'Ground robot lawnmower survey of an area or strip (proposal).', {'type': 'object',
            'required': ['robot_id', 'area'], 'properties': {'robot_id': {'type': 'string'}, 'area': AREA}},
            PROPOSE, run, types=GROUND, motion=True, phrases=dict(
    vi=['{ROBOT} khảo sát mặt đất {AREA}', 'cho {ROBOT} đi rà soát {AREA}'],
    en=['{ROBOT} survey {AREA} on the ground', 'have {ROBOT} comb {AREA}'],
    ko=['{ROBOT} {AREA} 지상 수색해', '{ROBOT} {AREA} 훑어봐']))
