"""Team NLU network: the UGV unified NLU (training/nlu/net.py) without the drive head. A shared multilingual encoder
with three heads: sentence kind, task/skill acts (multi-label) and BIO slot tags. Desktop only (torch + transformers)."""
import torch
from torch import nn

from training.command_model.net import BASE, base_encoder, tiny_encoder, tokenizer  # noqa: F401  (re-export)
from .labels import ACTS, KINDS, MAX_LEN, TAGS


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
        offs = [tuple(o) for o in enc['offset_mapping'][i].tolist()]
        t = piece_tags(offs, r['spans'])
        tags[i, :len(t)] = torch.tensor(t)
        tags[i, enc['attention_mask'][i] == 0] = -100
    kind = torch.tensor([KINDS.index(r['kind']) for r in rows])
    acts = torch.tensor([[float(a in r['acts']) for a in ACTS] for r in rows])
    return dict(input_ids=enc['input_ids'], attention_mask=enc['attention_mask'], tags=tags, kind=kind, acts=acts)


class TeamNet(nn.Module):
    def __init__(self, encoder, dropout=.1):
        super().__init__()
        self.encoder = encoder
        h = encoder.config.hidden_size
        self.drop = nn.Dropout(dropout)
        self.kind = nn.Linear(h, len(KINDS))
        self.acts = nn.Linear(h, len(ACTS))
        self.tags = nn.Linear(h, len(TAGS))

    def forward(self, input_ids, attention_mask):
        x = self.drop(self.encoder(input_ids=input_ids, attention_mask=attention_mask).last_hidden_state)
        c = x[:, 0]
        return self.kind(c), self.acts(c), self.tags(x)


def loss_fn(out, batch):
    k, a, t = out
    return (nn.functional.cross_entropy(k, batch['kind'])
            + nn.functional.binary_cross_entropy_with_logits(a, batch['acts'])
            + nn.functional.cross_entropy(t.reshape(-1, t.shape[-1]), batch['tags'].reshape(-1), ignore_index=-100))
