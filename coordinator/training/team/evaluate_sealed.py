"""Evaluate once on the sealed set: (a) parser only, (b) NLU only, (c) full pipeline. No tuning happens here.
  cd coordinator && PYTHONPATH=. ~/miniconda3/envs/multi_agent_ugv/bin/python -m training.team.evaluate_sealed \
      --model ~/.local/state/orgcs-coordinator/models/team_nlu_v1 --out /tmp/sealed_results.json
"""
import argparse
import hashlib
import json
import time
from collections import defaultdict
from pathlib import Path

from orgcs_coordinator.config import Config
from orgcs_coordinator.interpreter import Interpreter
from orgcs_coordinator.team import parser as tp
from orgcs_coordinator.team.build import Result, build
from orgcs_coordinator.team.nlu_assemble import assemble
from orgcs_coordinator.team.nlu_model import TeamNlu

from .judge import AREA, DETS, TEAM, gold_key, gold_pred, key

SEALED = Path(__file__).resolve().parent / 'sealed' / 'team_test_v1.jsonl'
REQ = dict(team=[dict(robot_id=r.robot_id, vehicle_type=r.vehicle_type, role=r.role) for r in TEAM],
           area=AREA, detections=DETS)


def spans_of(p):
    return sorted((s['tag'], s['text'].lower()) for s in p['spans'])


def run(rows, model):
    """-> per-system list of dicts {key, kind, acts, slots, ms}; kind/acts/slots only for systems with a model."""
    out = defaultdict(list)
    plain = Interpreter(Config())
    full = Interpreter(Config(), team_nlu=model)
    for r in rows:
        req = dict(REQ, text=r['text'], pending=True, lang=r['lang'])
        t = time.time()
        a = plain.interpret(req)
        ta = (time.time() - t) * 1000
        t = time.time()
        pred = model.predict(r['text'])
        from .judge import ctx
        res = assemble(pred, ctx(r['lang']), True, model.thresholds)
        tb = (time.time() - t) * 1000
        t = time.time()
        c = full.interpret(req)
        tc = (time.time() - t) * 1000
        wrap = lambda d: key(Result(d['outcome'], '', d['tasks']))   # noqa: E731
        out['parser'].append(dict(key=wrap(a), ms=ta, source=a['source']))
        out['nlu'].append(dict(key=key(res), ms=tb, pred=pred))
        out['full'].append(dict(key=wrap(c), ms=tc, source=c['source']))
    return out


def summarise(rows, results, name, gold):
    per = defaultdict(lambda: dict(n=0, right=0, executed=0, wrong=0, clarify=0, kind=0, acts=0, slots=0, ms=0.))
    wrong_examples = []
    for r, x, g in zip(rows, results, gold):
        for lang in (r['lang'], 'all'):
            d = per[lang]
            d['n'] += 1
            ok = x['key'] == g
            d['right'] += ok
            d['ms'] += x['ms']
            d['clarify'] += x['key'][0] == 'clarify'
            if x['key'][0] in ('call', 'stop'):
                d['executed'] += 1
                d['wrong'] += not ok
            if 'pred' in x:
                p = x['pred']
                d['kind'] += p['kind'] == r['kind']
                d['acts'] += sorted(a for a, v in p['acts'].items() if v >= .8) == sorted(r['acts'])
                d['slots'] += spans_of(p) == sorted((t, s.lower()) for t, s in r['slots'])
        if not ok:
            wrong_examples.append(dict(text=r['text'], lang=r['lang'], gold=g, got=x['key'],
                                       executed_wrong=x['key'][0] in ('call', 'stop')))
    out = {}
    for lang, d in per.items():
        n = d['n']
        out[lang] = dict(rows=n, plan_exact=d['right'] / n, executed=d['executed'], executed_wrong=d['wrong'],
                         executed_wrong_rate=d['wrong'] / max(d['executed'], 1), executed_wrong_per_row=d['wrong'] / n,
                         clarify_rate=d['clarify'] / n, ms_per_sentence=d['ms'] / n)
        if name == 'nlu':
            out[lang].update(kind_acc=d['kind'] / n, acts_exact=d['acts'] / n, slots_exact=d['slots'] / n)
    return out, wrong_examples


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--model', required=True)
    ap.add_argument('--out', required=True)
    a = ap.parse_args()
    rows = [json.loads(l) for l in open(SEALED, encoding='utf-8') if l.strip()]
    model = TeamNlu(Path(a.model).expanduser())
    model.predict('warm up')
    gold = [gold_key(r) for r in rows]
    res = run(rows, model)
    report = dict(sealed_sha256=hashlib.sha256(SEALED.read_bytes()).hexdigest(), rows=len(rows), systems={}, failures={})
    for name in ('parser', 'nlu', 'full'):
        report['systems'][name], report['failures'][name] = summarise(rows, res[name], name, gold)
    report['source_counts_full'] = {s: sum(x['source'] == s for x in res['full']) for s in {x['source'] for x in res['full']}}
    Path(a.out).write_text(json.dumps(report, ensure_ascii=False, indent=1))
    print(json.dumps(report['systems'], ensure_ascii=False, indent=1))


if __name__ == '__main__':
    main()
