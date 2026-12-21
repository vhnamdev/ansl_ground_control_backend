"""NLU-first gate evaluation: per threshold T, how many sentences the NLU answers alone and how many of those differ
from gold. Gold = intents_from_pred on the gold labels (confidence 1).
  cd coordinator && PYTHONPATH=. ~/miniconda3/envs/multi_agent_ugv/bin/python -m training.team.eval_nlu_first MODEL_DIR"""
import json
import re
import sys
from pathlib import Path

from orgcs_coordinator.planner.nlu_goals import decisive, intents_from_pred
from orgcs_coordinator.team.nlu_model import TeamNlu

from orgcs_coordinator.team.model import resolve_robot

from .judge import ctx, gold_pred

HERE = Path(__file__).resolve().parent
SETS = dict(sealed=HERE / 'sealed' / 'team_test_v1.jsonl', heldout=HERE / 'heldout_20261214.jsonl')
TS = (0.8, 0.9, 0.95, 0.98, 0.99, 0.995, 0.999)


PARTICLE = re.compile(r'^(the |a )|(을|를|에게|한테|에|으로|로)$')


def k(r, lang):
    """Comparable plan: act + who it resolves to + target with articles / Korean particles removed."""
    if r is None or r[0] != 'intents':
        return r and r[0]
    c = ctx(lang)
    return tuple(sorted((i.name, tuple(x for x in resolve_robot(i.robot_text, c)[1] if len(resolve_robot(i.robot_text, c)[1]) < len(c.team)),
                         PARTICLE.sub('', i.target_text.lower().strip()).strip()) for i in r[1]))


def main(model_dir):
    nlu = TeamNlu(model_dir)
    for name, path in SETS.items():
        rows = [json.loads(line) for line in path.read_text().splitlines() if line.strip()]
        data = []
        for r in rows:
            p = nlu.predict(r['text'])
            data.append((r, p, k(intents_from_pred(p, ctx(r['lang']), nlu.thresholds), r['lang']), k(intents_from_pred(gold_pred(r), ctx(r['lang']), nlu.thresholds), r['lang'])))
        print(f'{name}: {len(rows)} rows; gold not assemblable: {sum(g is None for *_, g in data)}')
        for t in TS:
            gated = [(r, got, g) for r, p, got, g in data if isinstance(got, tuple) and p['kind'] != 'stop' and decisive(p, t)]
            unj = [(r['text'], got, r['kind'], r['acts']) for r, got, g in gated if g is None]
            wrong = [(r['text'], got, g) for r, got, g in gated if g is not None and got != g]
            print(f'  T={t}: NLU alone {len(gated)}/{len(rows)}, wrong {len(wrong)}, gold unassemblable (judge by hand) {len(unj)}')
            for u in unj:
                print('     UNJUDGED', u)
            for w in wrong:
                print('     WRONG', w)
    # ungated reference: everything the NLU would execute as intents today
        ex = [(r['text'], got, g) for r, p, got, g in data if isinstance(got, tuple) and got != g]
        print(f'  ungated NLU intents wrong: {len(ex)} / {sum(isinstance(got, tuple) for _, _, got, _ in data)}')


if __name__ == '__main__':
    main(sys.argv[1])
