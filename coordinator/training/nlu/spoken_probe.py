"""Compare candidates on development data, reporting exact calls and post-assembly numeric grounding.

Never use this output to claim an independent sealed-set improvement.
"""
import argparse
from collections import Counter, defaultdict
import hashlib
import json
from pathlib import Path
import statistics
import time
from ugv_coordinator.nlu import NluModel
from ugv_coordinator.quantities import grounded_call
from eval.nlu.train import judge


def proposal_type(call):
    if call.get('tool') == 'stop':
        return 'stop'
    tasks = call.get('tasks', []) if call.get('tool') == 'plan' else [call]
    return 'motion' if any(t.get('tool') in ('drive', 'find', 'explore', 'go_to', 'go_to_object') for t in tasks) else 'other'


def evaluate(model_path, data_path):
    model = NluModel(model_path)
    model.predict('stop')
    groups = defaultdict(Counter)
    reasons = Counter()
    times = []
    errors = []
    for index, line in enumerate(Path(data_path).read_text().splitlines()):
        row = json.loads(line)
        t = time.perf_counter()
        pred, (outcome, value) = model.interpret(row['text'], row['lang'], row.get('active', ()))
        times.append(1000 * (time.perf_counter() - t))
        j = judge(row, outcome, value)
        if j is None:
            continue
        if outcome != 'call':
            reasons[str(value or outcome)] += 1
        grounded = False
        if outcome == 'call':
            try:
                grounded_call(value, row['text'])
                grounded = True
            except ValueError:
                reasons['numeric_grounding'] += 1
        for key in ('all', 'lang=' + row['lang'], 'shape=' + row['shape']):
            g = groups[key]
            g['n'] += 1
            g['correct'] += int(j[0])
            g['wrong_call'] += int(j[1])
            if j[1]:
                g['wrong_' + proposal_type(value)] += 1
            g['grounded_correct_call'] += int(outcome == 'call' and j[0] and grounded)
        if j[1] or (row['kind'] == 'stop' and not j[0]):
            errors.append(dict(index=index, text=row['text'], lang=row['lang'], shape=row['shape'],
                               expected_kind=row['kind'], gold=row.get('gold'), outcome=outcome, proposal=value,
                               kind=pred['kind'], kind_p=pred['kind_p'], direction=pred['dir'], dir_p=pred['dir_p']))
    result = dict(model=str(model_path), data=str(data_path), model_sha256=hashlib.sha256((Path(model_path)/'model.bin').read_bytes()).hexdigest(),
                  ms_p50=statistics.median(times), ms_p95=sorted(times)[int(.95*(len(times)-1))],
                  groups={k: dict(v, accuracy=v['correct']/v['n']) for k, v in groups.items()}, reasons=dict(reasons),
                  errors=errors,
                  evaluation='synthetic_development_not_sealed', always_confirm_policy='not simulated; raw proposals scored')
    return result


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--model', required=True)
    ap.add_argument('--data', required=True)
    ap.add_argument('--out', required=True)
    a = ap.parse_args()
    r = evaluate(a.model, a.data)
    Path(a.out).write_text(json.dumps(r, ensure_ascii=False, indent=2)+'\n')
    print(json.dumps(r['groups']['all']))


if __name__ == '__main__':
    main()
