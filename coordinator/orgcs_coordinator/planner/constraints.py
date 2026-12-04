"""Constraint words -> {prefer, exclude, only} lists of robot ids, roles or vehicle types; returns the text without them.
vi/en: marker then references ("ưu tiên ugv-001", "trừ uav", "only quadruped"); ko: references then marker ("ugv-001 우선")."""
import re
import unicodedata

from ..team.model import ID_TOKEN, ROLE_WORDS, TYPE_WORDS, has_any
from ..team.nlu_assemble import _flat

MARK = dict(prefer=r'uu tien|prefer', exclude=r'tru|khong dung|except|exclude|without', only=r'chi dung|only')
KO_MARK = dict(prefer='우선', exclude='제외', only='만(?![가-힣])')
_ASCII = sorted({w for d in (ROLE_WORDS, TYPE_WORDS) for ws in d.values() for w in ws if w.isascii()}, key=len, reverse=True)
_HANGUL = sorted({w for d in (ROLE_WORDS, TYPE_WORDS) for ws in d.values() for w in ws if not w.isascii()}, key=len, reverse=True)
_ID = r'[a-z][a-z0-9]*-\d+'
REF = r'(?:%s|%s)(?![a-z0-9-])' % (_ID, '|'.join(map(re.escape, _ASCII)))
KREF = r'(?:%s|%s|%s)' % (_ID, '|'.join(map(re.escape, _ASCII)), '|'.join(map(re.escape, _HANGUL)))
SEP = r'(?:\s*(?:,|&|va|and)\s*|\s+)'
RX = {k: re.compile(r'(?<![a-z])(?:%s)\s+(%s(?:%s%s)*)' % (v, REF, SEP, REF)) for k, v in MARK.items()}
KRX = {k: re.compile(r'(%s(?:[\s,]*%s)*)\s*(?:을|를)?\s*(?:%s)' % (KREF, KREF, v)) for k, v in KO_MARK.items()}


def _items(fragment):
    items = ID_TOKEN.findall(fragment)
    fragment = ID_TOKEN.sub(' ', fragment)          # 'uav-001' must not also count as the type word 'uav'
    for role, ws in ROLE_WORDS.items():
        if has_any(fragment, ws):
            items.append(role)
    for typ, ws in TYPE_WORDS.items():
        if has_any(fragment, ws):
            items.append(typ)
    return items


def parse_constraints(text):
    """-> (constraints, text without the constraint phrases). Only non-empty keys are present."""
    text = unicodedata.normalize('NFC', text)
    flat = _flat(text)
    out, cuts = {}, []
    for k in MARK:
        for m in list(RX[k].finditer(flat)) + list(KRX[k].finditer(flat)):
            items = _items(m.group(1))
            if items:
                out.setdefault(k, [])
                out[k] += [i for i in items if i not in out[k]]
                cuts.append(m.span())
    for s, e in sorted(cuts, reverse=True):
        text = text[:s] + ' ' + text[e:]
    return out, ' '.join(text.split())
