# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/parser.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Rule-based parser that runs first: commands it fully understands are sent without any model.

Same conservative contract as the post-LLM guard (guard.py): a tool call only when every part of the command is
understood, otherwise None and the LLM answers. On top of the guard's finds / cancel / distance it understands:
  - go to x, y on its own ('drive to 10, -6', 'đi đến điểm 10, -6', '10, -6으로 가줘');
  - explore, explore then list, list ('what is on the map', 'trên bản đồ có gì', '지도에 뭐가 있어');
  - a list after finds ('find the black truck, then tell me what is on the map');
  - Korean conjunctions inside a word ('오토바이랑': label spans are masked before the command is split).
"""
import re

from . import guard
from .guard import FILLER, FIND, LABEL_WORDS, QUESTION, SPLIT, XY, _scan, recover

GO = {'en': re.compile(r'\b(go|drive|move|head|navigate|travel|come back|return)\b(\s+(over|back))?(\s+to)?'
                       r'(\s+(the\s+)?(coordinates?|point|position|location))?', re.I),
      'vi': re.compile(r'\b(di chuyển|di chuyen|quay về|quay ve|đi|di|chạy|chay|về|ve)\b(\s+(đến|tới|den|toi|về|ve))?'
                       r'(\s+(điểm|diem|tọa độ|toa do|vị trí|vi tri))?', re.I),
      'ko': re.compile(r'(좌표)?\s*(으로|로)\s*(가|이동|와|돌아)')}
EXPLORE = {'en': re.compile(r'\bexplor(e|ing)\b', re.I), 'vi': re.compile(r'\b(khám phá|kham pha|thăm dò)\b', re.I),
           'ko': re.compile(r'탐색|탐험')}
LIST = {'en': re.compile(r"\b(what('s| is| are)( there)? on the map( right now| now)?|list (everything|all) (you|that you) (saw|found|have seen|see)|what (have you|did you|you) (found|find|saw|see|seen)"
                         r"( so far)?|list (everything|the objects|all objects|what you (saw|found))"
                         r"|tell me what (you (find|found|saw|see)|is on the map|you have found))\b\??", re.I),
        'vi': re.compile(r'((trên )?bản đồ( bây giờ| hiện tại)? có (những )?(gì|vật gì)|liệt kê (những|các) (gì|thứ|vật) (đã )?(thấy|tìm thấy)|liệt kê( các| những)?( vật)?'
                         r'( trên bản đồ)?|(cho (mình|tôi) biết )?(những gì|cái gì) (đã )?(thấy|tìm thấy))', re.I),
        'ko': re.compile(r'(지금\s*)?지도에 (뭐가|무엇이) 있(어|는지)\S*|본 것들?을? 알려\S*|찾은 것들?을? 알려\S*')}
EXTRA_FILLER = {'en': {'area', 'around', 'while', 'for', 'and', 'then', 'me', 'tell', 'the', 'a', 'please', 'go',
                       'some', 'bit', 'little'},
                'vi': {'khu', 'vực', 'vuc', 'xung', 'quanh', 'một', 'lúc', 'chút', 'rồi', 'roi', 'cho', 'biết', 'và',
                       'sau', 'đó', 'các', 'vật', 'trên', 'bản', 'đồ', 'mình', 'tôi'},
                'ko': {'주변을', '주변', '잠깐', '좀', '하고', '해', '해줘', '하고서', '한', '다음', '그리고', '알려줘'}}
SPLIT_KO = re.compile(r'(?:랑|과|와|하고)\s|,|(?:은|는|을|를)?\s*(?:찾은|찾고)\s*(?:다음|후에|나서)?')


def parse(text, lang='en', active=()):
    """A tool call for a command understood in full, else None (spec 2A). `active`: the coordinator's tasks."""
    lang = lang if lang in LABEL_WORDS else 'en'
    t = ' '.join(text.strip().split())
    if lang == 'ko':
        call = _with_masked_labels(t, active)
        if call is not None:
            return call
    head, tail_list = _split_list(t, lang)
    call = recover(head, lang, active) if head else None
    if call is not None:
        if tail_list and call.get('tool') == 'plan':
            ids = [x['id'] for x in call['tasks'] if x['tool'] == 'find']
            call['tasks'].append(dict(id=chr(ord('a') + len(call['tasks'])), tool='list', after=ids))
        return call if (not tail_list or call.get('tool') == 'plan') else None
    if not head and tail_list:
        return {'tool': 'plan', 'tasks': [dict(id='a', tool='list')]}
    if EXPLORE[lang].search(head) and not _labels(head, lang) and not XY.search(head):
        if _only(head, (EXPLORE[lang],), lang):
            tasks = [dict(id='a', tool='explore')]
            if tail_list:
                tasks.append(dict(id='b', tool='list', after=['a']))
            return {'tool': 'plan', 'tasks': tasks}
        return None
    m = XY.search(head)
    if m and not tail_list and GO[lang].search(head) and not _labels(head, lang) and not FIND[lang].search(head):
        rest = head[:m.start()] + ' ' + head[m.end():]
        if not QUESTION[lang].search(rest.replace('?', '')) and _only(rest, (GO[lang],), lang):
            return {'tool': 'plan', 'tasks': [dict(id='a', tool='go_to', x=float(m.group(1)), y=float(m.group(2)))]}
    return None


def _labels(text, lang):
    return _scan(text, LABEL_WORDS[lang], lang)


def _split_list(t, lang):
    """(command without a trailing list clause, True if there was one). A list clause alone gives ('', True)."""
    m = LIST[lang].search(t)
    if not m:
        return t, False
    head = (t[:m.start()] + ' ' + t[m.end():]).strip(' ,.?')
    head = re.sub(r'(\b(and|then|and then|rồi|và|sau đó)\b|,|하고|하고서)\s*$', '', head, flags=re.I).strip(' ,.')
    return head, True


def _only(text, patterns, lang):
    """True when nothing but the patterns and filler words is left."""
    for p in patterns:
        text = p.sub(' ', text)
    words = [w for w in re.findall(r'\w+', text.lower())]
    filler = FILLER[lang] | EXTRA_FILLER[lang]
    if lang == 'ko':
        words = [w for w in words if w not in filler and not re.fullmatch(r'(해|해줘|하자|해라|가|가줘|와|줘)\S*', w)]
    else:
        words = [w for w in words if w not in filler]
    return not words


def _with_masked_labels(t, active):
    """Korean: a conjunction glued to a label ('오토바이랑') would cut the label when the command is split; split on a
    copy where label spans are masked, then hand the guard a version with a space before the conjunction."""
    labels = _labels(t, 'ko')
    if len(labels) < 2:
        return None
    out, prev = [], 0
    for s, e, _ in labels:
        out.append(t[prev:e])
        rest = t[e:]
        m = re.match(r'(이랑|랑|하고)(?=\s)', rest)
        if m:
            out.append(' 와')
            prev = e + m.end()
        else:
            prev = e
    out.append(t[prev:])
    fixed = ''.join(out)
    if fixed == t:
        return None
    return parse(fixed, 'ko', active)


# ---- hints for a language model, built from the parser ----
ASK = {'en': re.compile(r'\b(still there|is there)\b.*\?|^\s*(tell me a joke|tell me something)', re.I),
       'vi': re.compile(r'\b(chứ|không)\s*\??\s*$|còn (ở )?đó|kể chuyện', re.I),
       'ko': re.compile(r'아직|농담|있어\?\s*$')}


def analyze(text, lang='en'):
    """Reliable pieces of a command the parser does not understand in full, or None (questions, chat, nothing found):
    {'finds': [(label, colour)], 'xy': (x, y) or None, 'explore', 'list', 'go_it', 'between', 'relation': bool}."""
    lang = lang if lang in LABEL_WORDS else 'en'
    t = ' '.join(text.strip().split())
    if ASK[lang].search(t) or (QUESTION[lang].search(t) and not LIST[lang].search(t)):
        return None
    labels = _labels(t, lang)
    finds = guard._assign_colours(t, labels, _scan(t, guard._colour_words(lang), lang), lang) if labels else []
    m = XY.search(t)
    p = dict(finds=finds, xy=(float(m.group(1)), float(m.group(2))) if m else None,
             explore=bool(EXPLORE[lang].search(t)), list=bool(LIST[lang].search(t) or REPORT[lang].search(t)),
             go_it=bool(guard.GO_IT[lang].search(t)), between=bool(guard.BETWEEN[lang].search(t)),
             relation=bool(guard.RELATION[lang].search(t)))
    return p if (p['finds'] or p['xy'] or p['explore'] or p['list']) else None


# 'report the map contents' / 'báo lại' / '보고해': a list request the LIST patterns do not cover
REPORT = {'en': re.compile(r'\breport\b|\bmap contents\b', re.I), 'vi': re.compile(r'\bbáo (lại|cáo)\b', re.I),
          'ko': re.compile(r'보고')}


def notes(p):
    """The hint line given to the LLM with the operator's words."""
    parts = [f"find {l} {c}".strip() for l, c in p['finds']]
    if p['relation'] and len(p['finds']) > 1:
        parts = parts[:1] + ['(the other object is a landmark: one search)']
    if p['xy']:
        parts.append(f"go to {p['xy'][0]:g}, {p['xy'][1]:g} after the searches")
    parts += [w for w, k in (('explore', 'explore'), ('list the map at the end', 'list'), ('go to it', 'go_it'),
                             ('distance between them', 'between')) if p[k]]
    return 'Parser notes (reliable, may be incomplete): ' + '; '.join(parts) + '.'


def complete(call, p):
    """Add what the parser is sure of and the LLM's plan lacks (explore, list, go to x, y); take the parser's colour
    for a find of the same label when the parser has exactly one such find with a colour. Nothing is removed."""
    if not p or not isinstance(call, dict) or call.get('tool') != 'plan':
        return call
    tasks = [dict(t) for t in call.get('tasks') or []]
    tools = [t.get('tool') for t in tasks]
    used = {t.get('id') for t in tasks}

    def new_id():
        for c in 'abcdefghijklmnopqrstuvwxyz':
            if c not in used:
                used.add(c)
                return c

    for t in tasks:
        if t.get('tool') == 'find':
            same = [c for l, c in p['finds'] if l == t.get('label')]
            if len(same) == 1 and same[0] and t.get('color') != same[0]:
                t['color'] = same[0]
    if p['explore'] and 'explore' not in tools:
        tasks.insert(0, dict(id=new_id(), tool='explore'))
    work = [t['id'] for t in tasks if t.get('tool') in ('find', 'explore')]
    if p['xy'] and not any(t.get('tool') == 'go_to' for t in tasks):
        tasks.append(dict(id=new_id(), tool='go_to', x=p['xy'][0], y=p['xy'][1], after=list(work)))
    if p['list'] and 'list' not in tools:
        tasks.append(dict(id=new_id(), tool='list', after=list(work)))
    return dict(call, tasks=tasks)
