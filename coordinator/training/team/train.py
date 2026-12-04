"""Fine-tune the team NLU, export it (OpenVINO f32 runtime + tokenizer + labels), then choose the confidence
thresholds on the generated validation split ONLY (target: executed calls at least 98 % right, then most rows right).
  cd coordinator && PYTHONPATH=. ~/miniconda3/envs/multi_agent_ugv/bin/python -m training.team.train \
      --data ~/.local/state/orgcs-coordinator/data/team_v1 --out ~/.local/state/orgcs-coordinator/models/team_nlu_v1
"""
import argparse
import itertools
import json
import random
import time
from pathlib import Path

import torch

from .export import export
from .judge import gold_key, score
from .net import BASE, TeamNet, base_encoder, encode, loss_fn, tokenizer

GRID = dict(kind=(.5, .7, .8, .9, .95, .98), act=(.5, .6, .8, .9, .95), span=(.3, .5, .7, .9))
MIN_PRECISION = .98


def load(path):
    return [json.loads(l) for l in open(path, encoding='utf-8') if l.strip()]


def choose_thresholds(rows, preds):
    gold, best = [gold_key(r) for r in rows], None
    for k, a, s in itertools.product(GRID['kind'], GRID['act'], GRID['span']):
        th = dict(kind=k, act=a, span=s)
        m = score(rows, preds, th, gold)
        key = (m['call_precision'] >= MIN_PRECISION, m['accuracy'], k + a + s)
        if best is None or key > best[0]:
            best = (key, th, m)
    return best[1], best[2]


def train(train_rows, val_rows, out, base=BASE, seed=0, epochs=4, batch=32, lr=5e-5, head_lr=1e-3):
    random.seed(seed)
    torch.manual_seed(seed)
    dev = 'cuda' if torch.cuda.is_available() else 'cpu'
    tok = tokenizer()
    net = TeamNet(base_encoder(base)).to(dev)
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
    train_seconds = time.time() - t0
    out = export(net, tok, out)
    from orgcs_coordinator.team.nlu_model import TeamNlu
    m = TeamNlu(out)
    t1 = time.time()
    preds = [m.predict(r['text']) for r in val_rows]
    ms = (time.time() - t1) / max(1, len(val_rows)) * 1000
    th, stats = choose_thresholds(val_rows, preds)
    (Path(out) / 'thresholds.json').write_text(json.dumps(th))
    kind_acc = sum(p['kind'] == r['kind'] for r, p in zip(val_rows, preds)) / max(1, len(val_rows))
    metrics = dict(base=base, seed=seed, epochs=epochs, batch=batch, train=len(train_rows), val=len(val_rows),
                   kind_acc=kind_acc, thresholds=th, ms_per_sentence_desktop_cpu=ms, train_seconds=train_seconds,
                   device=dev, log=log, **stats)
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
    d = Path(a.data).expanduser()
    m = train(load(d / 'train.jsonl'), load(d / 'val.jsonl'), a.out, a.base, a.seed, a.epochs)
    print(json.dumps({k: v for k, v in m.items() if k != 'log'}))


if __name__ == '__main__':
    main()
