# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/cmd_assemble.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Turns the command model's predictions into a tool call, in the
formats parser.parse returns, ('refuse', None), or ('unsure', reason) so the LLM takes the command.

prediction: {'text', 'kind': plan|stop|status|cancel|refuse, 'kind_p': float, 'acts': {act: prob},
             'spans': [{'tag': LABEL|COLOR|X|Y|OBJ|LANDMARK, 'text', 'start', 'end', 'p'}]}"""
import re

from .numbers import parse_number
from . import guard
from .tools import COLOUR_ALIAS, LABELS

THRESHOLDS = {'kind': .9, 'act': .8, 'span': .6}
MAX_FINDS = 4
LABEL_MAP = {**LABELS, **{k: v for lang in guard.LABEL_WORDS.values() for k, v in lang.items()}}
LABEL_MAP.pop('', None)
# people named by who they are (the model tags them as LABEL)
PERSON_WORDS = ('friend', 'my friend', 'guy', 'girl', 'boy', 'kid', 'child', 'lady', 'him', 'her',
                'cô ấy', 'anh ấy', 'bạn ấy', 'em bé', 'đứa trẻ', 'cô gái', 'chàng trai',
                '친구', '아이', '아저씨', '아주머니', '학생', '그 사람')
LABEL_MAP.update({w: 'person' for w in PERSON_WORDS})
COLOUR_MAP = {**{c: COLOUR_ALIAS.get(c, c) for c in guard.EN_COLOURS},
              **{k: v for k, v in COLOUR_ALIAS.items() if v}, **guard.VI_PLAIN}


def plain(text):
    """Vietnamese without tone marks, same length (one character per character)."""
    import unicodedata
    return ''.join(unicodedata.normalize('NFD', ch)[0] for ch in text.replace('đ', 'd').replace('Đ', 'D'))


LABEL_MAP.update({plain(k): v for k, v in list(LABEL_MAP.items()) if plain(k) != k and plain(k) not in LABEL_MAP})
COLOUR_MAP.update({plain(k): v for k, v in list(COLOUR_MAP.items()) if plain(k) != k and plain(k) not in COLOUR_MAP})
KO_PARTICLE = re.compile(r'(이랑|랑|하고|으로|로|을|를|이|가|은|는|도|와|과|에|의)$')


def _clean(text):
    return text.strip().strip('.,!?;:"\'').strip().lower()


def _lookup(text, table):
    """Longest known word inside the span text; else None."""
    t = _clean(text)
    if t in table:
        return table[t]
    hits = guard._scan(t, table, 'ko' if guard.HANGUL.search(t) else 'en')
    return max(hits, key=lambda h: h[1] - h[0])[2] if hits else None


def _label(text):
    v = _lookup(text, LABEL_MAP)
    if v is not None:
        return v
    t = _clean(text)
    return KO_PARTICLE.sub('', t) if guard.HANGUL.search(t) else t   # unknown: validation refuses it with a reason


def _colour(text):
    """Known colour, else the cleaned word: validation then refuses it with its reason instead of the robot searching
    for any colour."""
    v = _lookup(text, COLOUR_MAP)
    return v if v is not None else _clean(text)


def _number(text):
    return parse_number(text)


AFTER_LABEL = re.compile(r'^\s*(in|wearing|dressed in|that is|which is|painted)\s+(a |an |the )?$', re.I)


def _attach(labels, colours, lang, text=''):
    """Colour of each label, by word order (the nearest label would give '버스랑 빨간 옷을 입은 사람' the bus): vi: the label before the colour, else the one after; en: the label just
    before 'in / wearing / that is' + colour, else the label after, else before; ko: the label after, else before.
    Returns the colour span per label, or None when a label gets two."""
    got = [None] * len(labels)
    for c in colours:
        before = [i for i, l in enumerate(labels) if l['end'] <= c['start']]
        after = [i for i, l in enumerate(labels) if l['start'] >= c['end']]
        prev, nxt = (before[-1] if before else None), (after[0] if after else None)
        if lang == 'vi':
            best = prev if prev is not None else nxt
        elif lang == 'en' and prev is not None and AFTER_LABEL.match(text[labels[prev]['end']:c['start']]):
            best = prev
        else:
            best = nxt if nxt is not None else prev
        if best is None or got[best] is not None:
            return None
        got[best] = c
    return got


def assemble(pred, lang='en', active=(), th=THRESHOLDS):
    kind = pred.get('kind')
    if pred.get('kind_p', 0.) < th['kind']:
        return 'unsure', 'kind'
    spans = pred.get('spans') or []
    if any(s['p'] < th['span'] for s in spans):
        return 'unsure', 'span'
    if kind == 'refuse':
        return 'refuse', None
    if kind == 'stop':
        return 'call', {'tool': 'stop'}
    if kind == 'status':
        return 'call', {'tool': 'plan', 'tasks': [{'id': 'a', 'tool': 'status'}]}
    by = {t: [s for s in spans if s['tag'] == t] for t in ('LABEL', 'COLOR', 'X', 'Y', 'OBJ')}
    if kind == 'cancel':
        return _cancel(by, active)
    if kind != 'plan':
        return 'unsure', 'kind'
    probs = pred.get('acts') or {}
    if any(1 - th['act'] < p < th['act'] for p in probs.values()):
        return 'unsure', 'act'
    acts = {a for a, p in probs.items() if p >= th['act']}
    if not acts or len(acts & {'go_to', 'go_to_object', 'distance'}) > 1:
        return 'unsure', 'shape'
    if (by['LABEL'] or by['COLOR']) and 'find' not in acts:
        return 'unsure', 'spans without find'
    if (by['X'] or by['Y']) and 'go_to' not in acts:
        return 'unsure', 'xy without go_to'
    if by['OBJ'] and not acts & {'go_to_object', 'distance'}:
        return 'unsure', 'obj without act'

    tasks, ids = [], iter('abcdefghijklmnop')
    if 'explore' in acts:
        tasks.append(dict(id=next(ids), tool='explore'))
    finds = []
    if 'find' in acts:
        labels, colours = by['LABEL'], by['COLOR']
        if not labels and not colours:
            return 'unsure', 'find without object'
        if labels:
            got = _attach(labels, colours, lang, pred.get('text', ''))
            if got is None:
                return 'unsure', 'colour'
            pairs = [(_label(l['text']), _colour(c['text']) if c else '') for l, c in zip(labels, got)]
        else:
            pairs = [('', _colour(c['text'])) for c in colours]
        if len(pairs) > MAX_FINDS:
            return 'unsure', 'too many finds'
        for label, colour in pairs:
            finds.append(dict(id=next(ids), tool='find', label=label, color=colour))
        tasks += finds
    fids = [f['id'] for f in finds]
    work = [t['id'] for t in tasks]
    if 'go_to' in acts:
        if len(by['X']) != 1 or len(by['Y']) != 1:
            return 'unsure', 'xy'
        x, y = _number(by['X'][0]['text']), _number(by['Y'][0]['text'])
        if x is None or y is None:
            return 'unsure', 'xy'
        t = dict(id=next(ids), tool='go_to', x=x, y=y)
        if fids:
            t['after'] = list(fids)
        tasks.append(t)
    if 'go_to_object' in acts:
        objs = [_number(o['text']) for o in by['OBJ']]
        if len(fids) == 1 and not objs:
            tasks.append(dict(id=next(ids), tool='go_to_object', object=fids[0]))
        elif not fids and len(objs) == 1 and objs[0] is not None:
            tasks.append(dict(id=next(ids), tool='go_to_object', object=int(objs[0])))
        else:
            return 'unsure', 'go_to_object'
    if 'distance' in acts:
        objs = [_number(o['text']) for o in by['OBJ']]
        if len(fids) == 2 and not objs:
            tasks.append(dict(id=next(ids), tool='distance', a=fids[0], b=fids[1]))
        elif not fids and len(objs) == 2 and None not in objs:
            tasks.append(dict(id=next(ids), tool='distance', a=int(objs[0]), b=int(objs[1])))
        else:
            return 'unsure', 'distance'
    if 'list' in acts:
        t = dict(id=next(ids), tool='list')
        if work:
            t['after'] = list(work)
        tasks.append(t)
    return 'call', {'tool': 'plan', 'tasks': tasks}


def _cancel(by, active):
    open_tasks = [a for a in active if a.get('status') in ('pending', 'running') and a.get('tool') == 'find']
    want_l = {_label(s['text']) for s in by['LABEL']}
    want_c = {_lookup(s['text'], COLOUR_MAP) for s in by['COLOR']}
    if not open_tasks or not (want_l or want_c):
        return 'unsure', 'cancel'
    hit = [a for a in open_tasks if (not want_l or a.get('label') in want_l) and (not want_c or a.get('color') in want_c)]
    return ('call', {'tool': 'cancel', 'task': hit[0]['id']}) if len(hit) == 1 else ('unsure', 'cancel')
