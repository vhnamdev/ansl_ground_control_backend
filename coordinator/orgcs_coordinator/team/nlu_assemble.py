"""Team NLU prediction -> Result. The model only names acts and slots; resolution and checks are the same build() and
validators as the rule parser (never bypassed). Returns None whenever it is not sure (the caller asks back or tries the LLM).

pred = {text, kind, kind_p, acts: {name: p}, spans: [{tag, text, start, end, p}]}"""
import re
import unicodedata

from .build import Result, build
from .model import fold, resolve_robot
from .parser import Intent
from .plan import validate_plan
from .replies import describe, reply
from .tools import Invalid

THRESHOLDS = dict(kind=.8, act=.8, span=.6)
STOP_MIN = .5                    # stopping is always safe: a likely stop is executed (UGV NLU convention)
TASK_ACTS = ('scout_area', 'go_to', 'hold', 'return_home', 'list_detections',
             'takeoff', 'land', 'pause_mission', 'resume_mission', 'orbit', 'spiral_search', 'patrol', 'deliver')
SKILL_ACTS = ('rescue', 'regroup', 'recall', 'triage', 'perimeter')
ROBOT_TAGS = ('ROBOT', 'ROLE', 'TYPE', 'TEAM')
# Lexical placement only: which clause of a multi-act sentence carries which act the model already predicted.
# Tie-break order = dict order.
CLAUSE_RX = {k: re.compile(v) for k, v in dict(
    hold=r'\bhold\b|hover|loiter|\bstay\b|\bwait\b|\bkeep\b|\bgiu\b|dung yen|o yen|doi tai|doi o|cho o do|'
         r'treo|lo lung|대기|제자리|호버|가만히|기다려|유지',
    return_home=r've nha|quay ve|tro ve|rut ve|ve can cu|ve diem|ve lai|\bve\b|return|go home|come back|\bback\b|\bhome\b|'
                r'\bbase\b|\brtl\b|hoi huong|복귀|귀환|돌아와',
    scout_area=r'\bquet\b|trinh sat|tuan tra|kham pha|tham sat|khao sat|tim kiem|kiem tra|ra soat|luc soat|bay (mot )?vong|'
               r'scout|survey|sweep|search|patrol|\bscan\b|fly over|\bcover\b|look around|정찰|수색|탐색|훑어|둘러|살펴',
    go_to=r'\b(toi|den|di|chay|tien|qua|phai)\b|lai gan|\bsend\b|\bgo\b|\bmove\b|\bhead\b|\bdrive\b|approach|dispatch|'
          r'\bbring\b|navigate|\bfly\b|\broute\b|toward|보내|이동|출동|접근|(?<![가-힣])가(?![가-힣])|가(?=줘|라|봐|서|자)',
    list_detections=r'liet ke|danh sach|detections?|phat hien|탐지|발견',
    takeoff=r'cat canh|bay len|take ?off|launch|이륙|띄워',
    land=r'ha canh|dap xuong|\bland\b|touch down|착륙|내려',
    pause_mission=r'tam dung|\bpause\b|일시정지|잠깐 멈',
    resume_mission=r'tiep tuc|chay tiep|\bresume\b|continue|재개|계속',
    orbit=r'vong quanh|luon quanh|quan sat quanh|orbit|circle|선회|주위를 돌',
    spiral_search=r'xoan oc|spiral|expanding|나선|확장 수색',
    patrol=r'tuan tra|di tuan|canh gac|patrol|perimeter|guard|순찰|경계',
    deliver=r'tiep te|cho do|mang (do|tui|thuoc|nuoc)|deliver|supplies|medical kit|보급|전달|구급').items()}
LINK = re.compile(r'\s(?:roi|sau do|xong(?: roi)?|then|and then|after that|and after that)\s|'
                  r'(?:,\s*)?(?:그다음에?|그리고|그 후에)\s|(?<=하고)\s|(?<=가고)\s|(?<=오고)\s')
NAMED_AREA = re.compile(r'(?i)(?<![a-z가-힣])[a-d](?![a-z])|(?<![a-z])[a-d](?=구역)')


def _flat(text):
    """Length-preserving fold (one char in, one char out) so clause offsets stay valid."""
    out = []
    for ch in unicodedata.normalize('NFC', text).lower():
        out.append(ch if '가' <= ch <= '힣' else ('d' if ch == 'đ' else unicodedata.normalize('NFD', ch)[0]))
    return ''.join(out)


def _clause_ranges(text):
    flat = _flat(text)
    if len(flat) != len(text):
        return None
    cuts, pos = [], 0
    for m in LINK.finditer(flat):
        cuts.append((pos, m.start()))
        pos = m.end()
    cuts.append((pos, len(flat)))
    return [(s, e) for s, e in cuts if flat[s:e].strip(' ,.;!?')]


def _intent(act, spans, ctx):
    robot = ' '.join(s['text'] for s in spans if s['tag'] in ROBOT_TAGS)
    if robot and resolve_robot(robot, ctx)[0] == 'none':
        return None                              # a robot was named but in words we do not know: ask back, never widen
    tg = [s['text'] for s in spans if s['tag'] == 'TARGET']
    lat = [s['text'] for s in spans if s['tag'] == 'LAT']
    lon = [s['text'] for s in spans if s['tag'] == 'LON']
    if len(tg) > 1 or len(lat) > 1 or len(lon) > 1 or bool(lat) != bool(lon) or (tg and lat):
        return None
    if any(s['tag'] == 'AREA' and NAMED_AREA.search(s['text']) for s in spans):
        return None                              # a named area ("khu A") cannot be matched with the one drawn area
    target = tg[0] if tg else (f'{lat[0]}, {lon[0]}' if lat else '')
    if act in SKILL_ACTS:
        ids = {str(d['id']).lower(): str(d['id']) for d in ctx.detections}
        return Intent(act, 'skill', robot, target, detection_id=ids.get(target.lower(), '') if act == 'rescue' else '')
    return Intent(act, 'tool', robot, target)


def _merge(results, ctx):
    tasks, prev = [], []
    for res in results:
        ren = {t['id']: chr(ord('a') + len(tasks) + i) for i, t in enumerate(res.tasks)}
        cur = [dict(t, id=ren[t['id']], after=[ren[a] for a in t.get('after', [])] + prev) for t in res.tasks]
        tasks += cur
        prev = [t['id'] for t in cur]
    validate_plan(tasks, ctx)
    return Result('call', reply('proposal', ctx.lang, summary=describe(tasks, ctx.lang)), tasks)


def _multi(acts, spans, text, ctx):
    ranges = _clause_ranges(text)
    if not ranges or len(ranges) < 2:
        return None
    flat, intents, used = _flat(text), [], set()
    for s, e in ranges:
        hit = [a for a in CLAUSE_RX if a in acts and CLAUSE_RX[a].search(flat[s:e])]
        if not hit:
            return None
        act = hit[0]
        used.add(act)
        intent = _intent(act, [x for x in spans if s <= x['start'] < e], ctx)
        if intent is None:
            return None
        intents.append(intent)
    if used != set(acts):
        return None
    results = []
    for it in intents:
        res = build(it, ctx)
        if res.outcome != 'call':
            return res
        results.append(res)
    try:
        return _merge(results, ctx)
    except Invalid as e:
        return Result(e.kind, reply(e.key, ctx.lang, **e.kw))


def assemble(pred, ctx, pending=False, th=None):
    th = dict(THRESHOLDS, **(th or {}))
    text, lang = pred.get('text') or '', ctx.lang
    if not text.strip():
        return None
    kind, kp = pred.get('kind'), pred.get('kind_p', 0.)
    if kind == 'stop' and kp >= STOP_MIN:
        return Result('stop', reply('stop', lang), [dict(id='a', tool='stop', robot_id='all', args={}, after=[])])
    if kp < th['kind']:
        return None
    if kind in ('yes', 'no', 'cancel'):
        out = 'yes' if kind == 'yes' else 'no'
        return Result(out, reply(out, lang)) if pending else Result('refuse', reply('nothing_pending', lang))
    if kind == 'refuse':
        return Result('refuse', reply('chat', lang))
    if kind not in ('task', 'skill', 'status'):
        return None                                  # clarify (or a stop below STOP_MIN): ask back
    spans = pred.get('spans') or []
    if any(s['p'] < th['span'] for s in spans):
        return None
    if kind == 'status':
        intent = _intent('status', spans, ctx)
        return build(intent, ctx) if intent else None
    pool = TASK_ACTS if kind == 'task' else SKILL_ACTS
    acts = [a for a in pool if (pred.get('acts') or {}).get(a, 0.) >= th['act']]
    if not acts or (kind == 'skill' and len(acts) != 1):
        return None
    if len(acts) == 1:
        intent = _intent(acts[0], spans, ctx)
        return build(intent, ctx) if intent else None
    return _multi(acts, spans, text, ctx)
