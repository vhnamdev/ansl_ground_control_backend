"""Tool specs and per-task validators. A task: {id, tool, robot_id, args, after}."""
TOOLS = ('scout_area', 'go_to', 'hold', 'return_home', 'stop', 'status', 'list_detections',
         'takeoff', 'land', 'pause_mission', 'resume_mission', 'orbit', 'spiral_search', 'patrol', 'deliver')
ALLOWED_TYPES = {'scout_area': ('uav',), 'go_to': ('ugv', 'quadruped', 'uav'), 'hold': None, 'return_home': None,
                 'takeoff': ('uav',), 'land': ('uav',), 'pause_mission': None, 'resume_mission': None,
                 'orbit': ('ugv', 'quadruped', 'uav'), 'spiral_search': ('uav',), 'patrol': None, 'deliver': ('ugv', 'quadruped')}
TARGETED = ('go_to', 'orbit', 'spiral_search', 'deliver')
TEAMWIDE = ('stop', 'status', 'list_detections')


class Invalid(Exception):
    """kind: refuse | clarify; key: replies template key."""

    def __init__(self, kind, key, **kw):
        super().__init__(key)
        self.kind, self.key, self.kw = kind, key, kw


def valid_point(lat, lon):
    return isinstance(lat, (int, float)) and isinstance(lon, (int, float)) and abs(lat) <= 90 and abs(lon) <= 180


def valid_area(area):
    return (isinstance(area, list) and len(area) >= 3 and
            all(isinstance(p, (list, tuple)) and len(p) == 2 and valid_point(*p) for p in area))


def validate_task(task, ctx):
    tool, rid = task.get('tool'), task.get('robot_id')
    if tool not in TOOLS:
        raise Invalid('refuse', 'unknown_tool', tool=tool)
    if tool in TEAMWIDE:
        if tool != 'list_detections' and rid not in ('all', 'team') and ctx.robot(rid) is None:
            raise Invalid('refuse', 'unknown_robot', robot=rid)
        return
    robot = ctx.robot(rid)
    if robot is None:
        raise Invalid('refuse', 'unknown_robot', robot=rid)
    allowed = ALLOWED_TYPES[tool]
    if allowed is not None and robot.vehicle_type not in allowed:
        raise Invalid('refuse', 'not_allowed', tool=tool, robot=rid, vtype=robot.vehicle_type)
    args = task.get('args') or {}
    if tool in ('scout_area', 'patrol') and not valid_area(args.get('area')):
        raise Invalid('clarify', 'need_area')
    if tool in TARGETED:
        t = str(args.get('target', ''))
        kind, _, val = t.partition(':')
        if kind == 'detection':
            if not any(str(d.get('id')) == val for d in ctx.detections):
                raise Invalid('clarify', 'bad_target')
        elif kind == 'point':
            try:
                lat, lon = (float(x) for x in val.split(','))
            except ValueError:
                raise Invalid('clarify', 'bad_target')
            if not valid_point(lat, lon):
                raise Invalid('clarify', 'bad_target')
        else:
            raise Invalid('clarify', 'bad_target')
