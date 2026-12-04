# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/guard.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Post-LLM guard: recovers a clear command that the LLM answered without a tool call.

A held-out test set showed two costly failure classes: the LLM refuses an object it can
detect ("I can only detect cars, ..." for "find a white car"), or answers in text only ("I have stopped looking for
the red car" with no cancel sent). This module is a fixed rule, run only when the LLM sent no tool call in its turn.
It is deliberately conservative: it returns None (keep the LLM's answer) unless every part of the command is
understood. Understood parts:
  - finds: supported labels with their colours (EN / KO colour before the noun, 'in red' / 'wearing red' after it;
    VI colour after the noun);
  - after the finds: go to x, y; go to it (one find); the distance between them (two finds);
  - the distance between two numbered objects;
  - cancel of the one open task that the words name (label and / or colour).
Questions ("did you find ...", "what cars can you find?") and unsupported objects are left to the LLM.
"""
import re

from .tools import COLOUR_ALIAS

LABEL_WORDS = {
    'en': {'car': 'car', 'cars': 'car', 'vehicle': 'car', 'truck': 'truck', 'trucks': 'truck', 'pickup': 'truck',
           'bus': 'bus', 'buses': 'bus', 'person': 'person', 'people': 'person', 'man': 'person', 'men': 'person',
           'woman': 'person', 'women': 'person', 'pedestrian': 'person',
           'someone': 'person', 'somebody': 'person', 'human': 'person',
           'bicycle': 'bicycle', 'bike': 'bicycle',
           'motorcycle': 'motorcycle', 'motorbike': 'motorcycle'},
    'vi': {'xe ô tô': 'car', 'ô tô': 'car', 'xe hơi': 'car', 'xe con': 'car', 'oto': 'car', 'o to': 'car',
           'xe tải': 'truck', 'xe bán tải': 'truck', 'xe tai': 'truck', 'xe buýt': 'bus', 'xe buyt': 'bus',
           'xe bus': 'bus', 'xe đạp': 'bicycle', 'xe dap': 'bicycle', 'xe máy': 'motorcycle', 'xe may': 'motorcycle',
           'người': 'person', 'nguoi': 'person', 'xe': 'car'},
    'ko': {'자동차': 'car', '승용차': 'car', '차': 'car', '트럭': 'truck', '화물차': 'truck', '버스': 'bus',
           '사람': 'person', '보행자': 'person', '남자': 'person', '여자': 'person', '자전거': 'bicycle',
           '오토바이': 'motorcycle'},
}
EN_COLOURS = ('red', 'orange', 'yellow', 'green', 'blue', 'purple', 'brown', 'white', 'gray', 'grey', 'silver',
              'black')
VI_PLAIN = {'do': 'red', 'vang': 'yellow', 'xanh la': 'green', 'xanh duong': 'blue', 'nau': 'brown',
            'trang': 'white', 'xam': 'gray', 'bac': 'gray', 'den': 'black', 'tim': 'purple'}
HANGUL = re.compile(r'[가-힣]')


def _colour_words(lang):
    if lang == 'en':
        return {c: COLOUR_ALIAS.get(c, c) for c in EN_COLOURS}
    if lang == 'ko':
        return {k: v for k, v in COLOUR_ALIAS.items() if HANGUL.search(k)}
    vi = {k: v for k, v in COLOUR_ALIAS.items() if v and not HANGUL.search(k) and k not in EN_COLOURS}
    return dict(vi, **VI_PLAIN)


FIND = {'en': re.compile(r'\b(find|look(ing)? (around )?for|locate|search(ing)?( for)?|spot|track down)\b', re.I),
        'vi': re.compile(r'\b(tìm|tim|kiếm|kiem)\b', re.I), 'ko': re.compile(r'찾')}
QUESTION = {'en': re.compile(r'^\s*(what|which|how|why|did|have|has|do|does|is|are|where|when|who)\b|\bfound\b', re.I),
            'vi': re.compile(r'\b(chưa|chua|gì|nào|thấy|thay)\b', re.I),
            'ko': re.compile(r'(찾았|뭐|어떤|몇|있어\?|있니)')}
# a target described by where it is ('the bus near the truck') is one search, not two: left to the LLM
RELATION = {'en': re.compile(r'\b(near|next to|beside|behind|in front of|close to|by the|left of|right of)\b', re.I),
            'vi': re.compile(r'\b(gần|gan|cạnh|canh|bên cạnh|phía sau|phía trước|đằng sau|đằng trước)\b', re.I),
            'ko': re.compile(r'(옆|근처|뒤|앞|주변)에?')}
CANCEL = {'en': re.compile(r"\b(never ?mind|forget( about)?|cancel|drop|stop (looking|searching)|no need to (look|search)"
                           r"|don'?t (need to )?(look|search)|you can stop)\b", re.I),
          'vi': re.compile(r'\b(bỏ|bo|thôi|thoi|khỏi|khoi|hủy|huy|không cần|khong can|đừng)\b', re.I),
          'ko': re.compile(r'(그만|안 찾아도|찾지 않아도|찾지 마|취소|신경 (쓰지|안 써도) ?(마|돼))')}
XY = re.compile(r'(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)')
GO_IT = {'en': re.compile(r'\b(go|drive|head|move|come)( over| back)?( next)? to (it|him|her|that one)\b'
                          r'|\bapproach (it|him|her)\b', re.I),
         'vi': re.compile(r'\b(đi|di|chạy|chay)?\s*(tới|toi|đến|den|lại|lai|gần|gan)\s+(chỗ|cho|gần|gan)?\s*'
                          r'(nó|no|(người|nguoi|xe|vật|vat)\s+(đó|do|ấy|ay))\b', re.I),
         'ko': re.compile(r'(그쪽|그 옆|그 앞|거기|그 (사람|차|자동차|트럭|버스|물체))\S*\s*\S*')}
BETWEEN = {'en': re.compile(r'\b(how far apart|distance between (them|the two)|how far .*from each other)\b.*', re.I),
           'vi': re.compile(r'(khoảng cách giữa (chúng|hai)|cách nhau bao xa|khoang cach giua|cach nhau bao xa).*',
                            re.I),
           'ko': re.compile(r'(둘|두 \S+) 사이.*거리.*')}
DIST = {'en': re.compile(r'\b(distance|how far)\b', re.I), 'vi': re.compile(r'(khoảng cách|khoang cach|bao xa)', re.I),
        'ko': re.compile(r'(거리|떨어)')}
OBJ_NUM = {'en': re.compile(r'\b(?:objects?|#|and|from|to)\s*#?(\d+)\b', re.I),
           'vi': re.compile(r'\b(?:vật|vat)\s*(?:số|so)?\s*(\d+)', re.I), 'ko': re.compile(r'(\d+)\s*번')}
SPLIT = {'en': re.compile(r'\band\b|,|\bthen\b|\balso\b', re.I),
         'vi': re.compile(r'\bvà\b|\bva\b|\bvới\b|\bvoi\b|,|\brồi\b|\broi\b|\bxong\b|\bsau đó\b', re.I),
         'ko': re.compile(r'(?:랑|이랑|과|와|하고)\s|,|(?:은|는|을|를)?\s*(?:찾은|찾고)\s*(?:다음|후에|나서)?')}
VI_CLAUSE = re.compile(r'\b(rồi|roi|và|va|với|voi|xong|sau|,|tìm|tim)\b', re.I)
FILLER = {'en': {'please', 'now', 'too', 'for', 'me', 'right', 'away', 'quickly', 'could', 'you', 'can', 'would',
                 'i', 'need', 'want', 'to', 'the', 'a', 'an', 'it', 'up', 'out'},
          'vi': {'giúp', 'giup', 'tôi', 'toi', 'mình', 'minh', 'cho', 'nhé', 'nhe', 'đi', 'di', 'nha', 'với', 'luôn',
                 'ngay', 'chiếc', 'cái', 'một', 'mot', 'con', 'bạn', 'ban', 'hãy', 'hay'},
          'ko': {'줘', '주세요', '좀', '빨리', '지금', '해줘', '해', '찾아', '찾아줘', '찾아라'}}
TOKEN = re.compile(r'§\w+§')


def _scan(text, words, lang):
    """Non-overlapping, longest-first matches of `words` (dict surface -> value): [(start, end, value)]."""
    low, out, taken = text.lower(), [], []
    for w in sorted(words, key=len, reverse=True):
        pat = re.escape(w) if lang == 'ko' else r'(?<!\w)' + re.escape(w) + r'(?!\w)'
        for m in re.finditer(pat, low):
            s, e = m.span()
            if any(s < te and ts < e for ts, te in taken):
                continue
            if lang == 'ko' and w == '차' and s > 0 and not low[s - 1].isspace() and not _ko_colour_before(low, s):
                continue                                    # '주차' is parking, not a car
            taken.append((s, e))
            out.append((s, e, words[w]))
    return sorted(out)


def _ko_colour_before(low, s):
    return any(low[:s].endswith(k) for k in _colour_words('ko'))


def _assign_colours(text, labels, colours, lang):
    """Colour of each label occurrence (see module doc for the per-language rule)."""
    out, used = [], set()
    for i, (s, e, label) in enumerate(labels):
        prev_end = labels[i - 1][1] if i else 0
        next_start = labels[i + 1][0] if i + 1 < len(labels) else len(text)
        colour = ''
        if lang == 'vi':
            window = text[e:next_start]
            m = VI_CLAUSE.search(window)
            cut = e + (m.start() if m else len(window))
            after = [c for c in colours if e <= c[0] < cut and c[0] not in used]
            if after:
                colour = after[0][2]
                used.add(after[0][0])
        else:
            if lang == 'en':
                m = re.match(r'\s*(?:in|wearing|dressed in)\s+(?:a |an |the )?', text[e:next_start], re.I)
                if m:
                    hit = [c for c in colours if c[0] == e + m.end()]
                    if hit:
                        colour = hit[0][2]
                        used.add(hit[0][0])
            if not colour:
                before = [c for c in colours if prev_end <= c[0] < s and c[0] not in used]
                if before:
                    colour = before[-1][2]
                    used.add(before[-1][0])
        out.append((label, colour))
    return out


def _segments_ok(text, lang):
    """Every part of the command (split at 'and', 'then', commas ...) names a target, a known clause or nothing."""
    words = LABEL_WORDS[lang]
    for seg in SPLIT[lang].split(text):
        seg = FIND[lang].sub(' ', seg or '')
        if TOKEN.search(seg) or _scan(seg, words, lang):
            continue
        rest = [w for w in re.findall(r'\w+', seg.lower()) if w not in FILLER[lang]]
        if lang == 'ko':
            rest = [w for w in rest if not w.startswith('찾') and w not in FILLER['ko']]
        if rest:
            return False
    return True


def recover(text, lang='en', active=()):
    """A tool call ({'tool': 'plan', 'tasks': [...]} or {'tool': 'cancel', 'task': id}) for a clear command, else
    None. `active`: the coordinator's tasks (id, tool, status, label, color)."""
    lang = lang if lang in LABEL_WORDS else 'en'
    t = ' '.join(text.strip().split())
    labels = _scan(t, LABEL_WORDS[lang], lang)
    colours = _scan(t, _colour_words(lang), lang)
    open_tasks = [a for a in active if a.get('status') in ('pending', 'running') and a.get('tool') == 'find']
    if CANCEL[lang].search(t):
        if not open_tasks or not (labels or colours):
            return None
        want_l = {l for _, _, l in labels}
        want_c = {c for _, _, c in colours}
        hit = [a for a in open_tasks if (not want_l or a.get('label') in want_l)
               and (not want_c or a.get('color') in want_c)]
        return {'tool': 'cancel', 'task': hit[0]['id']} if len(hit) == 1 else None
    if FIND[lang].search(t):
        if QUESTION[lang].search(t) or RELATION[lang].search(GO_IT[lang].sub(' ', t)):
            return None
        work, tail = t, []
        m = XY.search(work)
        if m:
            tail.append(('go_to', float(m.group(1)), float(m.group(2))))
            work = work[:m.start()] + ' §xy§ ' + work[m.end():]
        for kind, rx in (('it', GO_IT[lang]), ('between', BETWEEN[lang])):
            m = rx.search(work)
            if m:
                tail.append((kind,))
                work = work[:m.start()] + f' §{kind}§ ' + work[m.end():]
        labels = _scan(work, LABEL_WORDS[lang], lang)
        if not labels or len(labels) > 4 or not _segments_ok(work, lang):
            return None
        finds = _assign_colours(work, labels, _scan(work, _colour_words(lang), lang), lang)
        ids = [chr(ord('a') + i) for i in range(len(finds))]
        tasks = [dict(id=i, tool='find', label=l, color=c) for i, (l, c) in zip(ids, finds)]
        for item in tail:
            nid = chr(ord('a') + len(tasks))
            if item[0] == 'go_to':
                tasks.append(dict(id=nid, tool='go_to', x=item[1], y=item[2], after=list(ids)))
            elif item[0] == 'it':
                if len(ids) != 1:
                    return None
                tasks.append(dict(id=nid, tool='go_to_object', object=ids[0]))
            else:
                if len(ids) != 2:
                    return None
                tasks.append(dict(id=nid, tool='distance', a=ids[0], b=ids[1]))
        return {'tool': 'plan', 'tasks': tasks}
    if DIST[lang].search(t) and not labels:
        nums = []
        for n in OBJ_NUM[lang].findall(t):
            if int(n) not in nums:
                nums.append(int(n))
        if len(nums) == 2 and (lang != 'en' or re.search(r'\bobjects?\b', t, re.I)):
            return {'tool': 'plan', 'tasks': [dict(id='a', tool='distance', a=nums[0], b=nums[1])]}
    return None
