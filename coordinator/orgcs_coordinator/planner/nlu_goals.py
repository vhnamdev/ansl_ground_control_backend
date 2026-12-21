"""Team NLU prediction -> intents (not tasks): the planner decides what to do with them. Same decision rules as
team/nlu_assemble.assemble (thresholds, stop, spans), minus the v1 task building."""
import re

from ..team.nlu_assemble import (CLAUSE_RX, SKILL_ACTS, STOP_MIN, TASK_ACTS, THRESHOLDS, _clause_ranges, _flat, _intent)

# Safety veto for opposite actions: the model decides, but a takeoff/land prediction that contradicts the only
# up/down words in the sentence is asked back ("rise and hover" was once predicted as land).
UP = re.compile(r'cat canh|bay len|len cao|len troi|take ?off|launch|airborne|\brise\b|\bup\b|climb|ascend|lift|이륙|띄워|날아|위로|올려')
DOWN = re.compile(r'ha canh|dap|ha xuong|xuong dat|\bland\b|\bdown\b|descend|touch ?down|착륙|착지|내려')


def _contradicts(act, flat):
    up, down = bool(UP.search(flat)), bool(DOWN.search(flat))
    return (act == 'land' and up and not down) or (act == 'takeoff' and down and not up)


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
    if any(_contradicts(a, _flat(text)) for a in acts):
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


def decisive(pred, t):
    """True when the NLU reading leaves nothing to settle: kind >= t, each act >= t or <= 1-t, every span >= t."""
    if pred.get('kind_p', 0.) < t:
        return False
    if any(1 - t < p < t for p in (pred.get('acts') or {}).values()):
        return False
    return all(s['p'] >= t for s in pred.get('spans') or [])
