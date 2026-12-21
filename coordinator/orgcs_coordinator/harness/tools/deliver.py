from ..registry import PROPOSE, GROUND, ToolError, Tool  # noqa: F401
from ..geo import resolve_target  # noqa: F401
from ..patterns import loop, orbit, spiral  # noqa: F401
from ...team.tools import valid_area  # noqa: F401


def run(st, args):
    t = resolve_target(st, args['target'])
    return dict(robot_id=args['robot_id'], args=dict(target=args['target'], item=str(args.get('item') or 'supplies')[:40],
                path=[[t['lat'], t['lon']]], hold_s=60))


TOOL = Tool('deliver', 'Ground robot brings supplies to a detection or point and waits there (proposal).', {'type': 'object', 'required': ['robot_id', 'target'], 'properties': {'robot_id': {'type': 'string'}, 'target': {'type': 'string'}, 'item': {'type': 'string'}}},
            PROPOSE, run, types=GROUND, motion=True, phrases=dict(vi=['{ROBOT} mang đồ tiếp tế tới {TARGET}', 'cho {ROBOT} chở túi y tế đến {TARGET}'], en=['{ROBOT} deliver supplies to {TARGET}', '{ROBOT} bring the medical kit to {TARGET}'], ko=['{ROBOT} {TARGET}에게 보급품 전달', '{ROBOT} {TARGET}에게 구급상자 가져가']))
