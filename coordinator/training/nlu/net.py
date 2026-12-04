"""Unified NLU network (plan 2026-11-20 Task 2): the command model B encoder with four heads, sentence kind, drive
direction, task acts (multi-label) and BIO slot tags. Rows with unknown spans / acts (v5 sentences) give no loss for
those heads. Desktop only (torch + transformers)."""
import torch
from torch import nn

from eval.command_model.generate import ACTS
from eval.command_model.net import BASE, MAX_LEN, base_encoder, tiny_encoder, tokenizer  # noqa: F401  (re-export)
from eval.nlu.generate import DIRS, KINDS

SPAN_TAGS = ('LABEL', 'COLOR', 'X', 'Y', 'OBJ', 'LANDMARK', 'DIST', 'DUR', 'SPEED')
TAGS = ('O',) + tuple(f'{p}-{t}' for t in SPAN_TAGS for p in 'BI')


def piece_tags(offsets, spans):
    out, first = [], set()
    for s, e in offsets:
        if s == e:
            out.append(-100)
            continue
        hit = next(((ss, se, t) for ss, se, t in spans if s < se and ss < e), None)
        if hit is None:
            out.append(0)
            continue
        key = (hit[0], hit[1])
        out.append(TAGS.index(('I-' if key in first else 'B-') + hit[2]))
        first.add(key)
    return out


def encode(tok, rows, max_len=MAX_LEN):
    enc = tok([r['text'] for r in rows], padding=True, truncation=True, max_length=max_len,
              return_offsets_mapping=True, return_tensors='pt')
    tags = torch.full(enc['input_ids'].shape, -100, dtype=torch.long)
    for i, r in enumerate(rows):
        if r.get('spans') is None:
            continue
        offs = [tuple(o) for o in enc['offset_mapping'][i].tolist()]
        t = piece_tags(offs, r['spans'])
        tags[i, :len(t)] = torch.tensor(t)
        tags[i, enc['attention_mask'][i] == 0] = -100
    kind = torch.tensor([KINDS.index(r['kind']) for r in rows])
    dirs = torch.tensor([DIRS.index(r.get('dir', 'none')) for r in rows])
    acts = torch.tensor([[float(a in (r.get('acts') or ())) for a in ACTS] for r in rows])
    acts_mask = torch.tensor([[0. if r.get('acts') is None else 1.] * len(ACTS) for r in rows])
    return dict(input_ids=enc['input_ids'], attention_mask=enc['attention_mask'], tags=tags, kind=kind, dir=dirs,
                acts=acts, acts_mask=acts_mask)


class NluNet(nn.Module):
    def __init__(self, encoder, dropout=.1):
        super().__init__()
        self.encoder = encoder
        h = encoder.config.hidden_size
        self.drop = nn.Dropout(dropout)
        self.kind = nn.Linear(h, len(KINDS))
        self.dir = nn.Linear(h, len(DIRS))
        self.acts = nn.Linear(h, len(ACTS))
        self.tags = nn.Linear(h, len(TAGS))

    def forward(self, input_ids, attention_mask):
        x = self.drop(self.encoder(input_ids=input_ids, attention_mask=attention_mask).last_hidden_state)
        c = x[:, 0]
        return self.kind(c), self.dir(c), self.acts(c), self.tags(x)


def loss_fn(out, batch):
    k, d, a, t = out
    loss = nn.functional.cross_entropy(k, batch['kind']) + nn.functional.cross_entropy(d, batch['dir'])
    m = batch['acts_mask']
    if m.sum() > 0:
        bce = nn.functional.binary_cross_entropy_with_logits(a, batch['acts'], reduction='none')
        loss = loss + (bce * m).sum() / m.sum()
    if (batch['tags'] != -100).any():
        loss = loss + nn.functional.cross_entropy(t.reshape(-1, t.shape[-1]), batch['tags'].reshape(-1),
                                                  ignore_index=-100)
    return loss
