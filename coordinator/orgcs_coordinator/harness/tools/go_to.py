from ..registry import PROPOSE, READ, STOP, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target


def run(st, args):
    resolve_target(st, args['target'])              # ToolError when unknown
    out = dict(target=args['target'])
    if 'path' in args:
        if not all(len(p) == 2 and abs(p[0]) <= 90 and abs(p[1]) <= 180 for p in args['path']):
            raise ToolError('bad_args', 'path points are [lat, lon]')
        out.update(path=args['path'], path_m=args.get('path_m', 0))
    return dict(robot_id=args['robot_id'], args=out)


TOOL = Tool('go_to', 'Robot goes to a detection or a lat,lon point (proposal).', {'type': 'object',
            'required': ['robot_id', 'target'], 'properties': {'robot_id': {'type': 'string'}, 'target': {'type': 'string'},
            # A* route from the map agent: waypoints after the start, the last one is the target.
            'path': {'type': 'array', 'minItems': 1, 'items': {'type': 'array', 'items': {'type': 'number'}}},
            'path_m': {'type': 'number'}}},
            PROPOSE, run, motion=True, phrases=dict(
    vi=['{ROBOT} tới {TARGET}', 'cho {ROBOT} đến {TARGET}', 'gửi {ROBOT} tới {TARGET}', '{ROBOT} chạy tới {TARGET}'],
    en=['{ROBOT} go to {TARGET}', 'send {ROBOT} to {TARGET}', 'move {ROBOT} to {TARGET}', 'dispatch {ROBOT} to {TARGET}'],
    ko=['{ROBOT} {TARGET}로 이동', '{ROBOT} {TARGET}에 가줘', '{ROBOT} {TARGET}으로 보내']))
