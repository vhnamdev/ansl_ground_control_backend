from ..registry import PROPOSE, GROUND, Tool


def run(st, args):
    return dict(robot_id=args['robot_id'], args={'after_gap': args['after_gap']} if args.get('after_gap') else {})


# The robot stores the task and drives itself (onboard navigation on its NUC); the coordinator does not steer.
TOOL = Tool('explore', 'Ground robot explores on its own with onboard navigation, then returns home (proposal).',
            {'type': 'object', 'required': ['robot_id'], 'properties': {'robot_id': {'type': 'string'}, 'after_gap': {'type': 'string'}}},
            PROPOSE, run, types=GROUND, motion=True,
            phrases=dict(vi=['{ROBOT} khám phá khu vực', 'cho {ROBOT} tự khám phá'], en=['{ROBOT} explore the area', 'send {ROBOT} to explore'],
                         ko=['{ROBOT} 구역 탐색해', '{ROBOT} 탐색 시작']))
