"""Command model network (spec 2026-11-16 trained command model, 3A / 3D): a pretrained multilingual encoder with three
heads, like an image classifier (kind), a multi-label classifier (acts) and a segmentation head over word pieces
(BIO tags). Desktop only (torch + transformers)."""
import torch
from torch import nn

from .generate import ACTS

KINDS = ('plan', 'stop', 'status', 'cancel', 'refuse')
SPAN_TAGS = ('LABEL', 'COLOR', 'X', 'Y', 'OBJ', 'LANDMARK')
TAGS = ('O',) + tuple(f'{p}-{t}' for t in SPAN_TAGS for p in 'BI')
MAX_LEN = 128
TOKENIZER = 'xlm-roberta-base'           # Multilingual-MiniLM uses the XLM-R sentencepiece vocabulary
BASE = 'microsoft/Multilingual-MiniLM-L12-H384'


def tokenizer(name=TOKENIZER):
    from transformers import AutoTokenizer
    return AutoTokenizer.from_pretrained(name)


def piece_tags(offsets, spans):
    """BIO tag id per word piece from character spans; special tokens (empty offsets) get -100 (ignored)."""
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
        t = piece_tags(offs, r.get('spans', []))
        tags[i, :len(t)] = torch.tensor(t)
        tags[i, enc['attention_mask'][i] == 0] = -100
    kind = torch.tensor([KINDS.index(r['kind']) for r in rows]) if all('kind' in r for r in rows) else None
    acts = torch.tensor([[float(a in r.get('acts', ())) for a in ACTS] for r in rows])
    return dict(input_ids=enc['input_ids'], attention_mask=enc['attention_mask'], tags=tags, kind=kind, acts=acts)


class CommandNet(nn.Module):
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
        return self.kind(x[:, 0]), self.acts(x[:, 0]), self.tags(x)

    @torch.no_grad()
    def predict_torch(self, tok, text):
        """kind_p and act probabilities, for checking the exported model."""
        self.eval()
        enc = tok([text], return_tensors='pt')
        k, a, _ = self(enc['input_ids'], enc['attention_mask'])
        k, a = k.softmax(-1)[0], a.sigmoid()[0]
        return dict(kind=KINDS[int(k.argmax())], kind_p=float(k.max()), acts={n: float(a[i]) for i, n in enumerate(ACTS)})


def loss_fn(out, batch):
    k, a, t = out
    loss = nn.functional.binary_cross_entropy_with_logits(a, batch['acts'])
    loss = loss + nn.functional.cross_entropy(t.reshape(-1, t.shape[-1]), batch['tags'].reshape(-1), ignore_index=-100)
    if batch.get('kind') is not None:
        loss = loss + nn.functional.cross_entropy(k, batch['kind'])
    return loss


def tiny_encoder(vocab=250002):
    """A 2-layer random-init encoder over the XLM-R vocabulary, for tests."""
    from transformers import BertConfig, BertModel
    cfg = BertConfig(vocab_size=vocab, hidden_size=32, num_hidden_layers=2, num_attention_heads=2,
                     intermediate_size=64, max_position_embeddings=514)
    return BertModel(cfg, add_pooling_layer=False)


def base_encoder(name=BASE):
    from transformers import AutoModel
    return AutoModel.from_pretrained(name, add_pooling_layer=False)
