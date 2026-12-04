"""Skills: fixed multi-robot plan templates. The NLU/LLM only picks a skill and fills parameters; expansion is
deterministic. Each returns a task list [{id, tool, robot_id, args, after}]."""
from .tools import Invalid

SKILLS = ('rescue', 'regroup', 'recall')


def _task(i, tool, rid, args=None, after=()):
    return dict(id=chr(ord('a') + i), tool=tool, robot_id=rid, args=args or {}, after=list(after))


def _scout(ctx):
    scouts = [r for r in ctx.team if r.role == 'scout' and r.vehicle_type == 'uav']
    return scouts if scouts else [r for r in ctx.team if r.vehicle_type == 'uav' and not r.role]


def rescue(ctx, area, detection_id=None):
    """scout_area(scout, area); with a known detection also go_to(supply), go_to(approach) after the scout task."""
    scouts = _scout(ctx)
    if len(scouts) != 1:
        raise Invalid('clarify' if scouts else 'refuse', 'no_scout' if not scouts else 'ambiguous_scout')
    tasks = [_task(0, 'scout_area', scouts[0].robot_id, {'area': area})]
    if detection_id:
        tasks += rescue_followup(ctx, detection_id, start=1, after=['a'])
    return tasks


def rescue_followup(ctx, detection_id, start=0, after=()):
    """Proposal for a `detection.found` event: send the supply and approach robots to the detection."""
    out = []
    for role in ('supply', 'approach'):
        for r in ctx.team:
            if r.role == role:
                out.append(_task(start + len(out), 'go_to', r.robot_id, {'target': f'detection:{detection_id}'}, after))
    if not out:
        raise Invalid('refuse', 'no_responders')
    return out


def regroup(ctx, lat, lon):
    ground = [r for r in ctx.team if r.vehicle_type in ('ugv', 'quadruped')]
    if not ground:
        raise Invalid('refuse', 'no_ground')
    return [_task(i, 'go_to', r.robot_id, {'target': f'point:{lat},{lon}'}) for i, r in enumerate(ground)]


def recall(ctx):
    if not ctx.team:
        raise Invalid('refuse', 'empty_team')
    return [_task(i, 'return_home', r.robot_id) for i, r in enumerate(ctx.team)]
