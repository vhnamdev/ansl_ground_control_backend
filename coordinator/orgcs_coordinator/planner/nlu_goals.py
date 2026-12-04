"""Team NLU prediction -> intents (not tasks): the planner decides what to do with them. Same decision rules as
team/nlu_assemble.assemble (thresholds, stop, spans), minus the v1 task building."""
from ..team.nlu_assemble import (CLAUSE_RX, SKILL_ACTS, STOP_MIN, TASK_ACTS, THRESHOLDS, _clause_ranges, _flat, _intent)


def intents_from_pred(pred, ctx, th=None):
    """-> ('stop',) | ('chat',) | ('nothing',) | ('intents', [Intent]) | None (not sure: ask back / use the parser)."""
    th = dict(THRESHOLDS, **(th or {}))
    text = pred.get('text') or ''
    if not text.strip():
        return None
    kind, kp = pred.get('kind'), pred.get('kind_p', 0.)
    if kind == 'stop' and kp >= STOP_MIN:
        return ('stop',)
    if kp < th['kind']:
        return None
    if kind in ('yes', 'no', 'cancel'):
        return ('nothing',)
    if kind == 'refuse':
        return ('chat',)
    if kind not in ('task', 'skill', 'status'):
        return None
    spans = pred.get('spans') or []
    if any(s['p'] < th['span'] for s in spans):
        return None
    if kind == 'status':
        it = _intent('status', spans, ctx)
        return ('intents', [it]) if it else None
    pool = TASK_ACTS if kind == 'task' else SKILL_ACTS
    acts = [a for a in pool if (pred.get('acts') or {}).get(a, 0.) >= th['act']]
    if not acts or (kind == 'skill' and len(acts) != 1):
        return None
    if len(acts) == 1:
        it = _intent(acts[0], spans, ctx)
        return ('intents', [it]) if it else None
    ranges = _clause_ranges(text)
    if not ranges or len(ranges) < 2:
        return None
    flat, intents, used = _flat(text), [], set()
    for s, e in ranges:
        hit = [a for a in CLAUSE_RX if a in acts and CLAUSE_RX[a].search(flat[s:e])]
        if not hit:
            return None
        used.add(hit[0])
        it = _intent(hit[0], [x for x in spans if s <= x['start'] < e], ctx)
        if it is None:
            return None
        intents.append(it)
    return ('intents', intents) if used == set(acts) else None
