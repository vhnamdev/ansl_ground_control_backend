"""Team NLU inference on the CPU through OpenVINO (same shape as ugv_nlu.nlu.NluModel, without the drive head).
Needs openvino, tokenizers and numpy. Directory: model.xml, tokenizer.json, labels.json, thresholds.json."""
import json
from pathlib import Path

import numpy as np

from .nlu_assemble import THRESHOLDS


def _softmax(x):
    e = np.exp(x - x.max(-1, keepdims=True))
    return e / e.sum(-1, keepdims=True)


class TeamNlu:
    def __init__(self, path, threads=1):
        import openvino as ov
        from tokenizers import Tokenizer
        p = Path(path)
        self.tok = Tokenizer.from_file(str(p / 'tokenizer.json'))
        lab = json.loads((p / 'labels.json').read_text())
        self.kinds, self.acts, self.tags, self.max_len = lab['kinds'], lab['acts'], lab['tags'], lab['max_len']
        th = p / 'thresholds.json'
        self.thresholds = dict(THRESHOLDS, **json.loads(th.read_text())) if th.exists() else dict(THRESHOLDS)
        core = ov.Core()
        self.net = core.compile_model(core.read_model(str(p / 'model.xml')), 'CPU',
                                      {'INFERENCE_PRECISION_HINT': 'f32', 'INFERENCE_NUM_THREADS': threads})

    def predict(self, text):
        empty = dict(text=text, kind='clarify', kind_p=0., acts={a: 0. for a in self.acts}, spans=[])
        if not text or not text.strip():
            return empty
        enc = self.tok.encode(text)
        if len(enc.ids) > self.max_len:
            return empty
        ids = np.array([enc.ids], np.int64)
        out = self.net([ids, np.ones_like(ids)])
        k, a, t = (out[i] for i in range(3))
        kp, ap, tp = _softmax(k[0]), 1. / (1. + np.exp(-a[0])), _softmax(t[0])
        return dict(text=text, kind=self.kinds[int(kp.argmax())], kind_p=float(kp.max()),
                    acts={n: float(ap[i]) for i, n in enumerate(self.acts)}, spans=self._spans(text, enc.offsets, tp))

    def _spans(self, text, offsets, tp):
        spans, cur = [], None
        for (s, e), probs in zip(offsets, tp):
            if s == e:
                continue
            tag, p = self.tags[int(probs.argmax())], float(probs.max())
            if tag == 'O':
                cur = None
                continue
            bio, name = tag.split('-', 1)
            if cur is not None and cur['tag'] == name and (bio == 'I' or s < cur['end']):
                cur['end'], cur['p'] = max(cur['end'], e), min(cur['p'], p)
                continue
            cur = dict(tag=name, start=s, end=e, p=p)
            spans.append(cur)
        out = []
        for sp in spans:
            seg = text[sp['start']:sp['end']]
            lead = len(seg) - len(seg.lstrip())
            seg = seg.strip()
            if seg:
                start = sp['start'] + lead
                out.append(dict(tag=sp['tag'], text=seg, start=start, end=start + len(seg), p=sp['p']))
        return out
