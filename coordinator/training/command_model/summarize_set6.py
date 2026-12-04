"""Sixth-set summary from the saved rows (no new scoring): paths, paired bootstrap CIs, wrong executions.

Rows saved before the final-review fix booked stop-rule turns as 'llm' (the stop rule answers before _run, so the
coordinator's last_path was empty); they are re-booked as 'stop' when the coordinator's stop rule matches the text.
  python3 -m eval.command_model.summarize_set6     (from ugv_ws)"""
import json
import sys
from pathlib import Path

WS = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(WS / 'src' / 'ugv_coordinator'))
from eval.decomposition_bench import path_summary  # noqa: E402
from eval.multi_target_lib import bootstrap_ci  # noqa: E402
from ugv_coordinator.coordinator import STOP, STOP_KO, STOP_SEARCH  # noqa: E402

O = WS / 'eval/results/command_model_test6'
NAMES = ['parser_only', 'model_only_s0', 'model_only_s1', 'model_only_s2', 'parser_model_s0', 'parser_model_s1',
         'parser_model_s2', 'parser_llm4b', 'parser_model_llm4b', 'parser_llm1.7b', 'parser_model_llm1.7b']
PAIRS = [('parser_model_llm4b', 'parser_llm4b'), ('parser_model_llm1.7b', 'parser_llm1.7b'),
         ('parser_model_llm1.7b', 'parser_llm4b'), ('parser_model_s0', 'parser_only')]


def stop_rule(text):
    rest = STOP_SEARCH.sub(' ', text)
    return bool(STOP.search(rest) or STOP_KO.search(rest))


def rows(name):
    out = json.loads((O / f'{name}.json').read_text())['rows']
    for r in out:
        if r['path'] == 'llm' and stop_rule(r['text']):
            r['path'] = 'stop'
    return out


def main():
    R = {n: rows(n) for n in NAMES}
    lines = []
    for n in NAMES:
        s = path_summary(R[n])
        wrong = sum(1 for r in R[n] if r['pred'] is not None and not r['exact'])
        llm = sum(r['path'] in ('llm', 'talk') for r in R[n])
        lines.append(f"{n:22s} exact {sum(r['exact'] for r in R[n])}/60  wrong executed {wrong}  LLM turns {llm}  "
                     f"commands without LLM {s['commands']['without_llm']:.0%} "
                     f"(exact {s['commands']['precision_without_llm']:.0%})  paths {s['paths']}")
    for a, b in PAIRS:
        m, lo, hi = bootstrap_ci([int(x['exact']) - int(y['exact']) for x, y in zip(R[a], R[b])])
        lines.append(f'{a} - {b}: exact {m:+.1%} [{lo:+.1%}, {hi:+.1%}]')
    (O / 'paired.txt').write_text('\n'.join(lines) + '\n')
    print('\n'.join(lines))


if __name__ == '__main__':
    main()
