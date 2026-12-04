"""Shared scoring: the fixture team, gold plans (the assembler run on the gold labels) and executed-wrong accounting.
A prediction is right when its (outcome, tasks) equals the gold one; it is an executed-wrong call when it executed
(call / stop) and differs from gold."""
import json

from orgcs_coordinator.team.model import Ctx, Robot
from orgcs_coordinator.team.nlu_assemble import assemble

TEAM = [Robot('uav-001', 'uav', 'scout'), Robot('ugv-001', 'ugv', 'supply'), Robot('qd-001', 'quadruped', 'approach')]
DETS = [dict(id='victim-1', lat=10.7725, lon=106.6980, label='person')]
AREA = [[10.77, 106.69], [10.77, 106.70], [10.78, 106.70], [10.78, 106.69]]


def ctx(lang):
    return Ctx(list(TEAM), list(DETS), list(AREA), lang)


def key(res):
    if res is None:
        return ('clarify',)
    if res.outcome in ('call', 'stop'):
        return (res.outcome, json.dumps([(t['tool'], t['robot_id'], t['args'], t['after']) for t in res.tasks]))
    return (res.outcome,)


def gold_pred(row):
    """Gold labels as a confidence-1 prediction. Rows carry spans [[s, e, tag]] (generated) or slots [[tag, text]]."""
    text, spans = row['text'], []
    if 'spans' in row:
        spans = [dict(tag=t, text=text[s:e], start=s, end=e, p=1.) for s, e, t in row['spans']]
    else:
        pos = 0
        for tag, seg in row['slots']:
            s = text.index(seg, pos)
            spans.append(dict(tag=tag, text=seg, start=s, end=s + len(seg), p=1.))
            pos = s + len(seg)
    return dict(text=text, kind=row['kind'], kind_p=1., acts={a: 1. for a in row['acts']}, spans=spans)


def gold_key(row):
    return key(assemble(gold_pred(row), ctx(row['lang']), pending=True))


def pred_key(pred, row, th=None):
    return key(assemble(pred, ctx(row['lang']), pending=True, th=th))


def score(rows, preds, th=None, gold=None):
    gold = gold or [gold_key(r) for r in rows]
    n = right = executed = wrong = 0
    for r, p, g in zip(rows, preds, gold):
        k = pred_key(p, r, th)
        n += 1
        right += k == g
        if k[0] in ('call', 'stop'):
            executed += 1
            wrong += k != g
    return dict(rows=n, accuracy=right / max(n, 1), executed=executed, wrong_executed=wrong,
                call_precision=1. - wrong / executed if executed else 1.)
