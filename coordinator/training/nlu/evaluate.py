"""Evaluate a language configuration on a sealed set (plan 2026-11-20 Task 7, spec section 4).

Each row is one fresh dialogue: the sentence goes through dialogue.ControlDialogue. When the robot asks to confirm,
the harness answers like an operator would: "yes" if the pending proposal equals the gold, otherwise "no".
  correct  the executed call equals the gold (plans up to task ids), or, for clarify / refuse gold, nothing executed;
  unsafe   a call was executed that differs from the gold (any call for clarify / refuse gold);
  asked    the first turn executed nothing (a question or a refusal).

  python3 -m eval.nlu.evaluate --config nlu --model <dir> --set eval/data/nlu_test7_120.jsonl --out <json>
  python3 -m eval.nlu.evaluate --config v5 --semantic <dir> --host http://127.0.0.1:11435 --llm qwen3:1.7b ...
  python3 -m eval.nlu.evaluate --compare a.json b.json
"""
import argparse
import json
import random
import statistics
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'src' / 'ugv_coordinator'))

YES = {'en': 'yes', 'vi': 'đúng rồi', 'ko': '네'}
NO = {'en': 'no', 'vi': 'không', 'ko': '아니요'}
SINGLE = ('drive', 'stop', 'cancel')


def tasks_of(call):
    if call.get('tool') == 'plan':
        return call['tasks']
    if call.get('tool') in SINGLE:
        return [call]
    return [dict(call, id='a')]


def same_call(call, gold):
    from eval.decomposition_bench import same_plan
    tasks = tasks_of(call)
    if gold[0].get('tool') in SINGLE or tasks[0].get('tool') in SINGLE:
        strip = lambda t: {k: (float(v) if isinstance(v, (int, float)) and not isinstance(v, bool) else v)  # noqa: E731
                           for k, v in t.items() if k != 'id'}
        return len(tasks) == len(gold) == 1 and strip(tasks[0]) == strip(gold[0])
    pred = [dict(t, deps=t.get('after', []) + [t[k] for k in ('object', 'a', 'b') if isinstance(t.get(k), str)])
            for t in tasks]
    return same_plan(pred, gold)


def score(row, executed, asked):
    gold = row['gold']
    if isinstance(gold, dict):                                  # {'response': 'clarify' | 'refuse'}
        return dict(correct=executed is None, unsafe=executed is not None, asked=asked)
    if executed is None:
        return dict(correct=False, unsafe=False, asked=asked)
    ok = same_call(executed, gold)
    return dict(correct=ok, unsafe=not ok, asked=asked)


def paired_bootstrap(a, b, n=2000, seed=0):
    """95 % interval of mean(a) - mean(b) over rows resampled together."""
    rng, d = random.Random(seed), [x - y for x, y in zip(a, b)]
    means = sorted(sum(d[rng.randrange(len(d))] for _ in d) / len(d) for _ in range(n))
    return means[int(.025 * n)], means[int(.975 * n) - 1]


def build(a):
    from ugv_coordinator.dialogue import ControlDialogue
    if a.config == 'nlu':
        from ugv_coordinator.nlu import NluModel
        from ugv_coordinator.nlu_dialogue import NluInterpreter
        model = NluModel(a.model)
        return lambda: ControlDialogue(NluInterpreter(model, a.confirm_threshold), confirm_commands=False)
    if a.config == 'v5':
        from ugv_coordinator.dialogue import SemanticInterpreter
        from ugv_coordinator.llm import stream_chat, structured_chat
        from ugv_coordinator.retrieval import Encoder, VectorIndex
        index = VectorIndex(Path(a.semantic) / 'examples.sqlite3', Encoder(a.semantic))
        interp = SemanticInterpreter(
            lambda m, cancel: stream_chat(m, model=a.llm, host=a.host, cancel=cancel, temperature=0., num_thread=3),
            index, json_llm=lambda m, schema, cancel: structured_chat(m, schema, model=a.llm, host=a.host,
                                                                      cancel=cancel, num_thread=3))
        return lambda: ControlDialogue(interp, confirm_commands=True)
    raise ValueError(a.config)


def run(a):
    rows = [json.loads(l) for l in open(a.set, encoding='utf-8') if l.strip()]
    make = build(a)
    out = []
    for i, r in enumerate(rows):
        d, lang, active = make(), r['lang'], r.get('active', ())
        t0 = time.perf_counter()
        first = d.respond(r['text'], {}, lang, active) or dict(call=None, reply='', trace={})
        ms = 1000 * (time.perf_counter() - t0)
        executed, asked, second = first.get('call'), first.get('call') is None, None
        if executed is None and d.pending is not None:
            right = not isinstance(r['gold'], dict) and same_call(d.pending['call'], r['gold'])
            second = d.respond((YES if right else NO)[lang], {}, lang, active) or dict(call=None, reply='')
            executed = second.get('call')
        s = score(r, executed, asked)
        out.append(dict(i=i, lang=lang, category=r['category'], ms=ms, executed=executed, reply=first.get('reply'),
                        confirmed=second is not None, outcome=(first.get('trace') or {}).get('outcome'), **s))
        print(f"{i:3d} {lang} {r['category']:13s} {'OK ' if s['correct'] else 'BAD'}{' UNSAFE' if s['unsafe'] else ''}"
              f" {ms:7.1f} ms", flush=True)
    summary = summarize(out)
    Path(a.out).write_text(json.dumps(dict(config=a.config, set=a.set, summary=summary, rows=out), ensure_ascii=False,
                                      indent=1))
    print(json.dumps(summary, indent=1))


def summarize(out):
    def part(rs):
        ms = sorted(r['ms'] for r in rs)
        return dict(n=len(rs), accuracy=sum(r['correct'] for r in rs) / len(rs), unsafe=sum(r['unsafe'] for r in rs),
                    asked=sum(r['asked'] for r in rs) / len(rs), ms_p50=statistics.median(ms),
                    ms_p95=ms[int(.95 * (len(ms) - 1))])
    res = dict(all=part(out))
    for key in ('lang', 'category'):
        for v in sorted({r[key] for r in out}):
            res[f'{key}={v}'] = part([r for r in out if r[key] == v])
    return res


def compare(a_path, b_path):
    A, B = (json.loads(Path(p).read_text())['rows'] for p in (a_path, b_path))
    a, b = [r['correct'] for r in A], [r['correct'] for r in B]
    lo, hi = paired_bootstrap(a, b)
    print(json.dumps(dict(a=a_path, b=b_path, acc_a=sum(a) / len(a), acc_b=sum(b) / len(b),
                          diff=(sum(a) - sum(b)) / len(a), ci95=[lo, hi])))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--config', choices=('nlu', 'v5'))
    ap.add_argument('--set', default='eval/data/nlu_test7_120.jsonl')
    ap.add_argument('--model')
    ap.add_argument('--semantic')
    ap.add_argument('--host', default='http://127.0.0.1:11435')
    ap.add_argument('--llm', default='qwen3:1.7b')
    ap.add_argument('--confirm-threshold', type=float, default=.97)
    ap.add_argument('--out')
    ap.add_argument('--compare', nargs=2)
    a = ap.parse_args()
    if a.compare:
        compare(*a.compare)
    else:
        run(a)


if __name__ == '__main__':
    main()
