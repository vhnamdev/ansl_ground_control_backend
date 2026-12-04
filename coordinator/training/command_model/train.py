"""Fine-tune the command model on generated data, export it, and choose the confidence thresholds on the generated
validation split (spec 2026-11-16 trained command model, 3D / 4: never on a human set).

  ~/miniconda3/envs/multi_agent_ugv/bin/python -m eval.command_model.train --data <dir> --out <model dir> --seed 0
"""
import argparse
import itertools
import json
import random
import sys
import time
from pathlib import Path

import torch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'src' / 'ugv_coordinator'))
from .export import export  # noqa: E402
from .generate import ACTS  # noqa: E402
from .net import BASE, CommandNet, base_encoder, encode, loss_fn, tokenizer  # noqa: E402

GRID = dict(kind=(.5, .7, .8, .9, .95, .98), act=(.6, .7, .8, .9, .95), span=(.3, .5, .6, .7, .8, .9))
MIN_PRECISION = .98


def load(path):
    return [json.loads(l) for l in open(path, encoding='utf-8') if l.strip()]


def correct(row, outcome, call):
    """Whether an assembled answer matches a generated row: refusals refuse (or, for unknown objects, validation
    refuses); calls equal the gold plan up to ids."""
    from ugv_coordinator.plan import validate_plan
    from eval.decomposition_bench import same_plan
    gold = row['gold']
    if gold == {'refuse': True}:
        return outcome == 'refuse' or (outcome == 'call' and not validate_plan(call)[0])
    if outcome != 'call':
        return False
    if call['tool'] in ('stop', 'cancel'):
        return call == gold[0]
    pred = [dict(t, deps=t.get('after', []) + [t[k] for k in ('object', 'a', 'b') if isinstance(t.get(k), str)])
            for t in call['tasks']]
    return same_plan(pred, gold)


def choose_thresholds(rows, preds):
    from ugv_coordinator.cmd_assemble import assemble
    best = None
    for k, a, s in itertools.product(GRID['kind'], GRID['act'], GRID['span']):
        th = dict(kind=k, act=a, span=s)
        cov = ok = 0
        for r, p in zip(rows, preds):
            outcome, call = assemble(p, r['lang'], r.get('active', ()), th)
            if outcome != 'unsure':
                cov += 1
                ok += correct(r, outcome, call)
        prec = ok / cov if cov else 0.
        key = (prec >= MIN_PRECISION, cov, k + a + s)
        if best is None or key > best[0]:
            best = (key, th, dict(coverage=cov / len(rows), precision=prec))
    return best[1], best[2]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--base', default=BASE)
    ap.add_argument('--data', required=True)
    ap.add_argument('--out', required=True)
    ap.add_argument('--seed', type=int, default=0)
    ap.add_argument('--epochs', type=int, default=4)
    ap.add_argument('--batch', type=int, default=32)
    ap.add_argument('--lr', type=float, default=5e-5)
    ap.add_argument('--head-lr', type=float, default=1e-3)
    a = ap.parse_args()
    random.seed(a.seed)
    torch.manual_seed(a.seed)
    dev = 'cuda' if torch.cuda.is_available() else 'cpu'
    tok = tokenizer()
    train, val = load(Path(a.data) / 'train.jsonl'), load(Path(a.data) / 'val.jsonl')
    net = CommandNet(base_encoder(a.base)).to(dev)
    heads = [p for n, p in net.named_parameters() if not n.startswith('encoder.')]
    opt = torch.optim.AdamW([{'params': net.encoder.parameters(), 'lr': a.lr}, {'params': heads, 'lr': a.head_lr}],
                            weight_decay=.01)
    steps = a.epochs * ((len(train) + a.batch - 1) // a.batch)
    sched = torch.optim.lr_scheduler.LambdaLR(opt, lambda i: min(1., (i + 1) / (.06 * steps)) *
                                              max(0., (steps - i) / steps))
    t0 = time.time()
    for ep in range(a.epochs):
        net.train()
        random.shuffle(train)
        total = 0.
        for i in range(0, len(train), a.batch):
            b = {k: (v.to(dev) if v is not None else None) for k, v in encode(tok, train[i:i + a.batch]).items()}
            loss = loss_fn(net(b['input_ids'], b['attention_mask']), b)
            opt.zero_grad()
            loss.backward()
            torch.nn.utils.clip_grad_norm_(net.parameters(), 1.)
            opt.step()
            sched.step()
            total += float(loss.detach()) * len(train[i:i + a.batch])
        print(f'epoch {ep + 1}: loss {total / len(train):.4f} ({time.time() - t0:.0f} s)', flush=True)
    out = export(net, tok, a.out)
    from ugv_coordinator.cmd_model import CommandModel
    m = CommandModel(out)
    t1 = time.time()
    preds = [m.predict(r['text']) for r in val]
    ms = (time.time() - t1) / len(val) * 1000
    th, stats = choose_thresholds(val, preds)
    (Path(out) / 'thresholds.json').write_text(json.dumps(th))
    kind_acc = sum(p['kind'] == r['kind'] for r, p in zip(val, preds)) / len(val)
    acts_acc = sum(all((p['acts'][x] >= .5) == (x in r['acts']) for x in ACTS) for r, p in zip(val, preds)) / len(val)
    metrics = dict(base=a.base, seed=a.seed, epochs=a.epochs, train=len(train), val=len(val), kind_acc=kind_acc,
                   acts_acc=acts_acc, thresholds=th, ms_per_command_desktop_cpu=ms, **stats)
    (Path(out) / 'val_metrics.json').write_text(json.dumps(metrics, indent=1))
    print(json.dumps(metrics))


if __name__ == '__main__':
    main()
