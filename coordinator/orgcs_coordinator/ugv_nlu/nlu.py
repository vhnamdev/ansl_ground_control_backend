# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/nlu.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Natural-language understanding on the robot, without an LLM: one fine-tuned multilingual encoder with four
heads (kind, drive direction, acts, BIO slots) on the CPU through OpenVINO, and the assembler that turns a prediction
into a tool call. No LLM. Needs only openvino, tokenizers and numpy.

assemble_nlu(pred, lang, active, th) -> (outcome, value):
  ('call', call)       a validated-shape tool call (drive / plan / stop / cancel)
  ('refuse', None)     chat or out of scope
  ('clarify', reason)  low confidence, ambiguous, unparsable number: ask back, never guess
  ('yes' | 'no', None) a confirmation reply (only meaningful with a pending proposal)
"""
import json
from pathlib import Path

import numpy as np

from .numbers import parse_number
from . import cmd_assemble
from .cmd_assemble import THRESHOLDS as B_THRESHOLDS, assemble as b_assemble

# Words that name an unspecified person, tagged LABEL by the model
for _w in ('anyone', 'anybody', 'ai', 'người nào', '누가', '누구'):
    cmd_assemble.LABEL_MAP.setdefault(_w, 'person')
CANCEL_TOOLS = ('explore', 'go_to', 'go_to_object')

THRESHOLDS = dict(B_THRESHOLDS, dir=.9)
STOP_MIN = .5                          # stopping is always safe: a likely stop is executed without asking
B_TAGS = ('LABEL', 'COLOR', 'X', 'Y', 'OBJ', 'LANDMARK')
NUM_KEY = {'DIST': 'distance_m', 'DUR': 'duration_s', 'SPEED': 'speed_mps'}


def assemble_nlu(pred, lang='en', active=(), th=None):
    th = dict(THRESHOLDS, **(th or {}))
    # Empty text asks back; a likely stop is executed at once
    text = pred.get('text') or ''
    if not text.strip():
        return 'clarify', 'empty'
    kind, kind_p = pred.get('kind'), pred.get('kind_p', 0.)
    if kind == 'stop' and kind_p >= STOP_MIN:
        return 'call', {'tool': 'stop'}
    # Not sure what kind of sentence it is: ask back. Replies that are not commands pass straight through
    if kind_p < th['kind']:
        return 'clarify', 'kind'
    if kind in ('refuse', 'yes', 'no', 'clarify'):
        return kind, None
    spans = pred.get('spans') or []
    # Driving: a confident direction, plus any distance / duration / speed written in the sentence
    if kind == 'drive':
        if pred.get('dir', 'none') == 'none' or pred.get('dir_p', 0.) < th['dir']:
            return 'clarify', 'direction'
        call = {'tool': 'drive', 'direction': pred['dir']}
        for s in spans:
            if s['tag'] not in NUM_KEY:
                continue
            if s['p'] < th['span']:
                return 'clarify', 'span'
            v = parse_number(s['text'], lang)
            if v is None or NUM_KEY[s['tag']] in call:
                return 'clarify', 'number'
            call[NUM_KEY[s['tag']]] = v
        return 'call', call
    if kind == 'cancel' and not any(s['tag'] in ('LABEL', 'COLOR') for s in spans):
        # cancel by activity ("cancel the exploring"): the acts head names the tool; exactly one running task of it
        tools = [t for t in CANCEL_TOOLS if (pred.get('acts') or {}).get(t, 0.) >= th['act']]
        open_ = [a for a in active if a.get('status') in ('pending', 'running') and a.get('tool') in tools]
        if len(tools) == 1 and len(open_) == 1:
            return 'call', {'tool': 'cancel', 'task': open_[0]['id']}
        return 'clarify', 'cancel'
    # Task commands (find, go to, explore, list, distance, status, cancel by object): the command model's assembler
    b_pred = dict(pred, spans=[s for s in spans if s['tag'] in B_TAGS])
    outcome, value = b_assemble(b_pred, lang, active, {k: th[k] for k in ('kind', 'act', 'span')})
    return ('clarify', value) if outcome == 'unsure' else (outcome, value)


def _softmax(x):
    e = np.exp(x - x.max(-1, keepdims=True))
    return e / e.sum(-1, keepdims=True)


class NluModel:
    """OpenVINO model directory written by eval.nlu.export: model.xml, tokenizer.json, labels.json, thresholds.json."""

    def __init__(self, path, threads=1):
        import openvino as ov
        from tokenizers import Tokenizer
        p = Path(path)
        self.tok = Tokenizer.from_file(str(p / 'tokenizer.json'))
        lab = json.loads((p / 'labels.json').read_text())
        self.kinds, self.dirs, self.acts, self.tags, self.max_len = (lab['kinds'], lab['dirs'], lab['acts'],
                                                                    lab['tags'], lab['max_len'])
        th = p / 'thresholds.json'
        self.thresholds = dict(THRESHOLDS, **json.loads(th.read_text())) if th.exists() else dict(THRESHOLDS)
        core = ov.Core()
        self.net = core.compile_model(core.read_model(str(p / 'model.xml')), 'CPU',
                                      {'INFERENCE_PRECISION_HINT': 'f32', 'INFERENCE_NUM_THREADS': threads})

    def predict(self, text):
        empty = dict(text=text, kind='clarify', kind_p=0., dir='none', dir_p=0., acts={a: 0. for a in self.acts},
                     spans=[])
        if not text or not text.strip():
            return empty
        enc = self.tok.encode(text)
        if len(enc.ids) > self.max_len:
            return empty
        ids = np.array([enc.ids], np.int64)
        out = self.net([ids, np.ones_like(ids)])
        k, d, a, t = (out[i] for i in range(4))
        kp, dp, ap, tp = _softmax(k[0]), _softmax(d[0]), 1. / (1. + np.exp(-a[0])), _softmax(t[0])
        return dict(text=text, kind=self.kinds[int(kp.argmax())], kind_p=float(kp.max()),
                    dir=self.dirs[int(dp.argmax())], dir_p=float(dp.max()),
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

    def interpret(self, text, lang='en', active=()):
        p = self.predict(text)
        return p, assemble_nlu(p, lang, active, self.thresholds)
