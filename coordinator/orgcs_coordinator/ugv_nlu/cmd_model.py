# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/cmd_model.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Runs the trained command model on the CPU: tokenizer + OpenVINO forward
(one thread, f32) -> the prediction dict read by cmd_assemble.assemble. Needs only openvino, tokenizers and numpy."""
import json
from pathlib import Path

import numpy as np

def try_load(path, log):
    """CommandModel(path) warmed up, or None (empty path = off; a load failure is logged, never raised)."""
    if not path:
        return None
    try:
        m = CommandModel(path)
        m.predict('find the red car')
        log(f'command model {path} ready')
        return m
    except Exception as exc:                       # missing openvino / tokenizers, bad path: run without the model
        log(f'command model {path} not loaded, running without it: {exc!r}')
        return None


UNSURE = dict(kind='refuse', kind_p=0., spans=[])


def _softmax(x):
    e = np.exp(x - x.max(-1, keepdims=True))
    return e / e.sum(-1, keepdims=True)


class CommandModel:
    def __init__(self, path, backend='openvino', threads=1):
        if backend != 'openvino':
            raise ValueError(f'unknown backend {backend}')
        import openvino as ov
        from tokenizers import Tokenizer
        p = Path(path)
        self.tok = Tokenizer.from_file(str(p / 'tokenizer.json'))
        lab = json.loads((p / 'labels.json').read_text())
        self.kinds, self.acts, self.tags, self.max_len = lab['kinds'], lab['acts'], lab['tags'], lab['max_len']
        th = p / 'thresholds.json'
        self.thresholds = json.loads(th.read_text()) if th.exists() else None
        self.config = {'INFERENCE_PRECISION_HINT': 'f32', 'INFERENCE_NUM_THREADS': threads}
        core = ov.Core()
        self.net = core.compile_model(core.read_model(str(p / 'model.xml')), 'CPU', self.config)

    def _unsure(self, text):
        return dict(UNSURE, text=text, acts={a: 0. for a in self.acts})

    def predict(self, text):
        if not text or not text.strip():
            return self._unsure(text)
        enc = self.tok.encode(text)
        if len(enc.ids) > self.max_len:
            return self._unsure(text)
        ids = np.array([enc.ids], np.int64)
        out = self.net([ids, np.ones_like(ids)])
        k, a, t = (out[i] for i in range(3))
        kp = _softmax(k[0])
        ap = 1. / (1. + np.exp(-a[0]))
        tp = _softmax(t[0])
        return dict(text=text, kind=self.kinds[int(kp.argmax())], kind_p=float(kp.max()),
                    acts={n: float(ap[i]) for i, n in enumerate(self.acts)}, spans=self._spans(text, enc.offsets, tp))

    def _spans(self, text, offsets, tp):
        spans, cur = [], None
        for (s, e), probs in zip(offsets, tp):
            if s == e:
                continue
            tag = self.tags[int(probs.argmax())]
            p = float(probs.max())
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
