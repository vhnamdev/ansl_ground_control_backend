"""Fine-tune the unified NLU, export it and choose the confidence thresholds on the generated validation split
(plan 2026-11-20 Task 3; never on a sealed set). Target: executed calls at least 98 % right, then most rows right.
  ~/miniconda3/envs/multi_agent_ugv/bin/python -m eval.nlu.train --data <dir> --out <model dir> --seed 0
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
from eval.command_model.train import correct as b_correct  # noqa: E402
from eval.nlu.export import export  # noqa: E402
from eval.nlu.net import BASE, NluNet, base_encoder, encode, loss_fn, tokenizer  # noqa: E402

GRID = dict(kind=(.5, .7, .8, .9, .95, .98), dir=(.5, .7, .9, .95), act=(.6, .8, .9, .95), span=(.3, .5, .7, .9))
MIN_PRECISION = .98


def load(path):
    return [json.loads(l) for l in open(path, encoding='utf-8') if l.strip()]


def judge(row, outcome, call):
    """(right, executed_wrong) for one generated row; None when the row cannot be judged (no gold for a call)."""
    kind = row['kind']
    if kind in ('yes', 'no', 'clarify'):
        return outcome == kind, outcome == 'call'
    if kind == 'refuse' and row.get('gold') in (None, {'refuse': True}):
        right = outcome == 'refuse' or (row.get('gold') is not None and b_correct(row, outcome, call))
        return right, outcome == 'call' and not right
    if kind == 'drive':
        if row.get('gold') is None:
            ok = outcome == 'call' and call == {'tool': 'drive', 'direction': row['dir']}
        else:
            ok = outcome == 'call' and call == row['gold'][0]
        return ok, outcome == 'call' and not ok
    if kind == 'stop':
        ok = outcome == 'call' and call == {'tool': 'stop'}
        return ok, outcome == 'call' and not ok
    if row.get('gold') is None:
        return None
    ok = b_correct(row, outcome, call)
    return ok, outcome == 'call' and not ok


def evaluate(rows, preds, th):
    from ugv_coordinator.nlu import assemble_nlu
    n = right = calls = wrong_calls = 0
    for r, p in zip(rows, preds):
        outcome, call = assemble_nlu(p, r['lang'], r.get('active', ()), th)
        j = judge(r, outcome, call)
        if j is None:
            continue
        n += 1
        right += j[0]
        calls += outcome == 'call'
        wrong_calls += j[1]
    return dict(rows=n, accuracy=right / n if n else 0., calls=calls,
                call_precision=1. - wrong_calls / calls if calls else 1.)


def choose_thresholds(rows, preds):
    best = None
    for k, d, a, s in itertools.product(GRID['kind'], GRID['dir'], GRID['act'], GRID['span']):
        th = dict(kind=k, dir=d, act=a, span=s)
        m = evaluate(rows, preds, th)
        key = (m['call_precision'] >= MIN_PRECISION, m['accuracy'], k + d + a + s)
        if best is None or key > best[0]:
            best = (key, th, m)
    return best[1], best[2]


def train(train_rows, val_rows, out, base=BASE, seed=0, epochs=4, batch=32, lr=5e-5, head_lr=1e-3, encoder=None,
          freeze_embeddings=False):
    random.seed(seed)
    torch.manual_seed(seed)
    dev = 'cuda' if torch.cuda.is_available() else 'cpu'
    tok = tokenizer()
    net = NluNet(encoder if encoder is not None else base_encoder(base)).to(dev)
    # Optional low-memory adaptation keeps pretrained token embeddings fixed, while encoder layers and heads train.
    if freeze_embeddings:
        net.encoder.embeddings.requires_grad_(False)
    heads = [p for n, p in net.named_parameters() if not n.startswith('encoder.')]
    opt = torch.optim.AdamW([{'params': net.encoder.parameters(), 'lr': lr}, {'params': heads, 'lr': head_lr}],
                            weight_decay=.01)
    steps = max(1, epochs * ((len(train_rows) + batch - 1) // batch))
    sched = torch.optim.lr_scheduler.LambdaLR(opt, lambda i: min(1., (i + 1) / (.06 * steps)) *
                                              max(0., (steps - i) / steps))
    rows, t0, log = list(train_rows), time.time(), []
    for ep in range(epochs):
        net.train()
        random.shuffle(rows)
        total = 0.
        for i in range(0, len(rows), batch):
            b = {k: v.to(dev) for k, v in encode(tok, rows[i:i + batch]).items()}
            loss = loss_fn(net(b['input_ids'], b['attention_mask']), b)
            opt.zero_grad()
            loss.backward()
            torch.nn.utils.clip_grad_norm_(net.parameters(), 1.)
            opt.step()
            sched.step()
            total += float(loss.detach()) * len(rows[i:i + batch])
        log.append(dict(epoch=ep + 1, loss=total / len(rows), seconds=time.time() - t0))
        print(json.dumps(log[-1]), flush=True)
    out = export(net, tok, out, compress=encoder is None)
    from ugv_coordinator.nlu import NluModel
    m = NluModel(out)
    t1 = time.time()
    preds = [m.predict(r['text']) for r in val_rows]
    ms = (time.time() - t1) / max(1, len(val_rows)) * 1000
    th, stats = choose_thresholds(val_rows, preds)
    (Path(out) / 'thresholds.json').write_text(json.dumps(th))
    kind_acc = sum(p['kind'] == r['kind'] for r, p in zip(val_rows, preds)) / max(1, len(val_rows))
    metrics = dict(base=base, seed=seed, epochs=epochs, train=len(train_rows), val=len(val_rows), kind_acc=kind_acc,
                   thresholds=th, ms_per_sentence_desktop_cpu=ms, log=log, **stats)
    metrics.update(batch=batch, freeze_embeddings=freeze_embeddings)
    (Path(out) / 'val_metrics.json').write_text(json.dumps(metrics, indent=1))
    return metrics


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--base', default=BASE)
    ap.add_argument('--data', required=True)
    ap.add_argument('--out', required=True)
    ap.add_argument('--seed', type=int, default=0)
    ap.add_argument('--epochs', type=int, default=4)
    a = ap.parse_args()
    m = train(load(Path(a.data) / 'train.jsonl'), load(Path(a.data) / 'val.jsonl'), a.out, a.base, a.seed, a.epochs)
    print(json.dumps({k: v for k, v in m.items() if k != 'log'}))


if __name__ == '__main__':
    main()
