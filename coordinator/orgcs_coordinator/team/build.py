"""Intent -> Result: resolve robot/target references, expand skills, validate the plan. Shared by the rule parser and
the optional LLM, so both go through exactly the same checks."""
from dataclasses import dataclass, field

from . import skills as sk
from .model import resolve_robot
from .parser import COORD, resolve_target
from .plan import validate_plan
from .replies import describe, reply
from .tools import Invalid


@dataclass
class Result:
    outcome: str
    reply: str
    tasks: list = field(default_factory=list)
    skill: str = None


def _t(i, tool, rid, args=None):
    return dict(id=chr(ord('a') + i), tool=tool, robot_id=rid, args=args or {}, after=[])


def _opts(ids):
    return ', '.join(ids)


def build(intent, ctx):
    lang = ctx.lang
    try:
        return _build(intent, ctx)
    except Invalid as e:
        kw = dict(e.kw)
        if e.key == 'ambiguous_robot' or e.key == 'ambiguous_target':
            kw['options'] = _opts(kw.get('options', []))
        return Result(e.kind, reply(e.key, lang, **kw))


def _one_robot(intent, ctx, verb_role=None, allow_all=False, default=None):
    status, ids = resolve_robot(intent.robot_text, ctx, verb_role)
    if status == 'unknown':
        raise Invalid('refuse', 'unknown_robot', robot=intent.robot_text.strip()[:40])
    if status == 'ambiguous':
        raise Invalid('clarify', 'ambiguous_robot', options=ids)
    if status == 'all':
        if allow_all:
            return ids
        raise Invalid('clarify', 'need_robot')
    if status == 'none':
        if default is not None:
            return default()
        raise Invalid('clarify', 'need_robot')
    return ids


def _target(intent, ctx, key):
    status, val = resolve_target(intent.target_text, ctx)
    if status == 'ambiguous':
        raise Invalid('clarify', 'ambiguous_target', options=val)
    if status == 'none':
        raise Invalid('clarify', 'no_detection' if not ctx.detections and 'point:' not in str(val) else key)
    return val


def _finish(tasks, ctx, skill=None):
    validate_plan(tasks, ctx)
    return Result('call', reply('proposal', ctx.lang, summary=describe(tasks, ctx.lang)), tasks, skill)


def _build(intent, ctx):
    n = intent.name
    if intent.kind in ('yes', 'no'):
        return Result(intent.kind, reply(intent.kind, ctx.lang))
    if intent.kind == 'skill':
        if n == 'rescue':
            return _finish(sk.rescue(ctx, ctx.area, intent.detection_id or None), ctx, 'rescue')
        if n == 'regroup':
            tgt = _target(intent, ctx, 'need_point')
            kind, _, val = tgt.partition(':')
            if kind == 'detection':
                d = next(d for d in ctx.detections if str(d['id']) == val)
                lat, lon = d['lat'], d['lon']
            else:
                lat, lon = (float(x) for x in val.split(','))
            return _finish(sk.regroup(ctx, lat, lon), ctx, 'regroup')
        if n == 'recall':
            return _finish(sk.recall(ctx), ctx, 'recall')
        raise Invalid('refuse', 'unknown_tool', tool=n)
    if n == 'list_detections':
        s = ', '.join(f'{d["id"]} ({d.get("label", "?")} {d["lat"]:.5f},{d["lon"]:.5f})' for d in ctx.detections)
        return Result('call', s or {'vi': 'Chưa có phát hiện nào.', 'ko': '탐지가 아직 없어요.'}.get(ctx.lang, 'No detections yet.'),
                      [_t(0, 'list_detections', 'team')])
    if n == 'status':
        ids = _one_robot(intent, ctx, allow_all=True, default=lambda: ['team'])
        ids = ['team'] if len(ids) > 1 or ids == ['team'] else ids
        return Result('call', reply('status', ctx.lang, who=ids[0] if ids[0] != 'team' else {'vi': 'cả đội', 'ko': '팀'}.get(ctx.lang, 'the team')), [_t(0, 'status', ids[0])])
    if n in ('hold', 'return_home'):
        ids = _one_robot(intent, ctx, allow_all=True)
        return _finish([_t(i, n, r) for i, r in enumerate(ids)], ctx)
    if n == 'scout_area':
        ids = _one_robot(intent, ctx, verb_role='scout',
                         default=lambda: [r.robot_id for r in ctx.team if r.vehicle_type == 'uav'])
        if not ids:
            raise Invalid('clarify', 'need_robot')
        if len(ids) != 1:
            raise Invalid('clarify', 'ambiguous_robot', options=ids)
        return _finish([_t(0, n, ids[0], {'area': ctx.area})], ctx)
    if n == 'go_to':
        ids = _one_robot(intent, ctx, verb_role='approach', allow_all=True)
        if resolve_robot(intent.robot_text, ctx, 'approach')[0] == 'all':        # whole team: ground robots only
            ids = [r.robot_id for r in ctx.team if r.vehicle_type in ('ugv', 'quadruped')]
            if not ids:
                raise Invalid('refuse', 'no_ground')
            tgt = _target(intent, ctx, 'need_target')
            return _finish([_t(i, n, r, {'target': tgt}) for i, r in enumerate(ids)], ctx)
        if len(ids) != 1:
            raise Invalid('clarify', 'ambiguous_robot', options=ids)
        return _finish([_t(0, n, ids[0], {'target': _target(intent, ctx, 'need_target')})], ctx)
    if n in ('takeoff', 'land', 'pause_mission', 'resume_mission'):
        uav = n in ('takeoff', 'land')
        ids = _one_robot(intent, ctx, allow_all=True,
                         default=(lambda: [r.robot_id for r in ctx.team if r.vehicle_type == 'uav']) if uav else None)
        if uav:
            ids = [r for r in ids if ctx.robot(r) and ctx.robot(r).vehicle_type == 'uav']
            if not ids:
                raise Invalid('refuse', 'not_allowed', tool=n, robot=intent.robot_text.strip()[:40] or '-', vtype='-')
        return _finish([_t(i, n, r) for i, r in enumerate(ids)], ctx)
    if n in ('orbit', 'spiral_search', 'deliver'):
        role = {'deliver': 'supply', 'spiral_search': 'scout', 'orbit': 'scout'}[n]
        pick = {'deliver': ('ugv', 'quadruped'), 'spiral_search': ('uav',), 'orbit': ('uav',)}[n]
        ids = _one_robot(intent, ctx, verb_role=role,
                         default=lambda: [r.robot_id for r in ctx.team if r.role == role] or
                                         [r.robot_id for r in ctx.team if r.vehicle_type in pick][:1])
        if len(ids) != 1:
            raise Invalid('clarify', 'ambiguous_robot' if ids else 'need_robot', options=ids)
        return _finish([_t(0, n, ids[0], {'target': _target(intent, ctx, 'need_target')})], ctx)
    if n == 'patrol':
        ids = _one_robot(intent, ctx, allow_all=True)
        return _finish([_t(i, n, r, {'area': ctx.area}) for i, r in enumerate(ids)], ctx)
    raise Invalid('refuse', 'unknown_tool', tool=n)
