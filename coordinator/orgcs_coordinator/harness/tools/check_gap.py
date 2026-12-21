from ..registry import PROPOSE, GROUND, Tool


def run(st, args):
    return dict(robot_id=args['robot_id'], args=dict(gap_id=args['gap_id'], x=args['x'], y=args['y'], tol_m=0.2))


# Drive to one of the robot's own map gaps (the web turns it into a goto nav task) to look through it.
TOOL = Tool('check_gap', "Ground robot drives to one open gap of its own map to check it (proposal).",
            {'type': 'object', 'required': ['robot_id', 'gap_id', 'x', 'y'],
             'properties': {'robot_id': {'type': 'string'}, 'gap_id': {'type': 'string'},
                            'x': {'type': 'number'}, 'y': {'type': 'number'}}},
            PROPOSE, run, types=GROUND, motion=True,
            # placeholders for the registry test only: exclude when registry_phrases is wired into training
            phrases=dict(vi=['{ROBOT} kiểm tra khe hở'], en=['{ROBOT} check the gap'], ko=['{ROBOT} 틈 확인해']))
