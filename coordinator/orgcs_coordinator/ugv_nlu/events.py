# Vendored from multi_agent_ugv/ugv_ws/src/ugv_coordinator/ugv_coordinator/events.py, copied 2026-11-30.
# Modifications: none to logic; only the package name in the (relative) imports is unchanged. No ROS dependency.
"""Mission events (/ugv/reply JSON) to short spoken English, Vietnamese or Korean. Templates, not the LLM: progress must be
spoken at once. Returns None for events that should not be spoken (frontier-by-frontier progress)."""
import re

LABEL_VI = {'car': 'xe ô tô', 'truck': 'xe tải', 'bus': 'xe buýt', 'person': 'người', 'bicycle': 'xe đạp',
            'motorcycle': 'xe máy', 'target': 'mục tiêu'}
COLOUR_VI = {'red': 'đỏ', 'orange': 'cam', 'yellow': 'vàng', 'green': 'xanh lá', 'blue': 'xanh dương',
             'purple': 'tím', 'brown': 'nâu', 'white': 'trắng', 'gray': 'xám', 'black': 'đen'}


def vi_object(desc):
    """'red car' -> 'xe ô tô màu đỏ'; 'black person' -> 'người mặc đồ đen'; 'unknown car' / 'car' -> 'xe ô tô'."""
    words = desc.split()
    label = words[-1] if words else 'target'
    colour = words[-2] if len(words) > 1 else ''
    name = LABEL_VI.get(label, label)
    if colour not in COLOUR_VI:
        return name
    return f'người mặc đồ {COLOUR_VI[colour]}' if label == 'person' else f'{name} màu {COLOUR_VI[colour]}'


LABEL_KO = {'car': '자동차', 'truck': '트럭', 'bus': '버스', 'person': '사람', 'bicycle': '자전거',
            'motorcycle': '오토바이', 'target': '목표물'}
COLOUR_KO = {'red': '빨간', 'orange': '주황색', 'yellow': '노란', 'green': '초록색', 'blue': '파란',
             'purple': '보라색', 'brown': '갈색', 'white': '흰', 'gray': '회색', 'black': '검은'}


def josa(word, with_final, without_final):
    """Korean particle after `word`: e.g. 을/를, 이/가, 은/는 depend on whether the last syllable ends in a consonant."""
    c = word.rstrip()[-1:] if word.strip() else ''
    has_final = '\uac00' <= c <= '\ud7a3' and (ord(c) - 0xAC00) % 28 != 0
    return with_final if has_final else without_final


def ko_object(desc):
    """'red car' -> '빨간 자동차'; 'black person' -> '검은 옷을 입은 사람'; 'unknown car' / 'car' -> '자동차'."""
    words = desc.split()
    label = words[-1] if words else 'target'
    colour = words[-2] if len(words) > 1 else ''
    name = LABEL_KO.get(label, label)
    if colour not in COLOUR_KO:
        return name
    return f'{COLOUR_KO[colour]} 옷을 입은 사람' if label == 'person' else f'{COLOUR_KO[colour]} {name}'


def _obj(what, a, b):
    """Korean object name with its particle, e.g. ('red car', '을', '를') -> '빨간 자동차를'."""
    o = ko_object(what)
    return o + josa(o, a, b)


def _progress(p, lang):
    """' (1 of 2)' / ' (1/2)' when the plan has more than one search, else ''."""
    if not p or len(p) != 2 or p[1] <= 1:
        return ''
    return f' ({p[0]} of {p[1]})' if lang == 'en' else f' ({p[0]}/{p[1]})'


def _distance(text):
    m = re.search(r'(\d+(?:\.\d+)?) m away', text)
    return round(float(m.group(1))) if m else None


def _articles(items):
    words = [('an ' if i[0] in 'aeiou' else 'a ') + i for i in items]
    return words[0] if len(words) == 1 else ', '.join(words[:-1]) + ' and ' + words[-1]


def _and_vi(items):
    return items[0] if len(items) == 1 else ', '.join(items[:-1]) + ' và ' + items[-1]


EN = dict(
    empty='There is nothing on the map yet.',
    explore_limit='I explored until the time limit.',
    found=lambda what, d, p='': f'I found the {what}{p}{f", about {d} metres from me" if d is not None else ""}. '
                                'It is marked on the map.',
    skipped=lambda what: f'I could not do that because the {what} was not found.',
    nothing='I explored everything I could reach but could not find it.',
    timeout='I ran out of time and could not finish the mission.',
    failed=lambda t: f'I could not complete that: {t}.',
    apart=lambda d, e: f'They are about {d} metres apart, give or take {e} metres.',
    listed=lambda items: f'On the map I have {_articles(items)}.',
    explored='I have finished exploring the area.',
    arrived='I have arrived.',
    other=lambda t: t[:1].upper() + t[1:] + ('.' if not t.endswith('.') else ''),
    closer=lambda what: f'I think I see a {what}. Going closer to check.',
    yielding=lambda what: f'Waiting for the {what} to cross.',
    resuming='The path is clear, moving on.',
)
VI = dict(
    empty='Trên bản đồ chưa có vật nào.',
    explore_limit='Mình đã khám phá hết thời gian cho phép.',
    found=lambda what, d, p='': f'Mình đã tìm thấy {vi_object(what)}{p}'
                                f'{f", cách mình khoảng {d} mét" if d is not None else ""}. Đã đánh dấu trên bản đồ.',
    skipped=lambda what: f'Mình không làm được việc đó vì chưa tìm thấy {vi_object(what)}.',
    nothing='Mình đã khám phá hết chỗ đi được nhưng không tìm thấy.',
    timeout='Mình đã hết thời gian mà chưa xong nhiệm vụ.',
    failed=lambda t: f'Mình không làm được việc đó: {t}.',
    apart=lambda d, e: f'Hai vật cách nhau khoảng {d} mét, sai số khoảng {e} mét.',
    listed=lambda items: f'Trên bản đồ có {_and_vi([vi_object(i) for i in items])}.',
    explored='Mình đã khám phá xong khu vực.',
    arrived='Mình đã tới nơi.',
    other=lambda t: f'Xong: {t}.',
    closer=lambda what: f'Hình như mình thấy {vi_object(what)}. Mình lại gần để kiểm tra.',
    yielding=lambda what: 'Mình đang nhường đường cho người đi bộ.' if what == 'person' else
                          f'Mình đang nhường đường cho {vi_object(what)}.',
    resuming='Đường đã thông, mình đi tiếp.',
)
KO = dict(
    empty='지도에 아직 확인된 물체가 없어요.',
    explore_limit='정해진 시간 동안 탐색을 마쳤어요.',
    found=lambda what, d, p='': f'{_obj(what, "을", "를")} 찾았어요{p}. ' +
                                (f'약 {d}미터 떨어져 있어요. ' if d is not None else '') + '지도에 표시했어요.',
    skipped=lambda what: f'{_obj(what, "을", "를")} 찾지 못해서 그 일은 할 수 없었어요.',
    nothing='갈 수 있는 곳을 모두 탐색했지만 찾지 못했어요.',
    timeout='시간이 다 되어서 임무를 끝내지 못했어요.',
    failed=lambda t: f'그 일은 하지 못했어요: {t}.',
    apart=lambda d, e: f'두 물체는 약 {d}미터 떨어져 있어요. 오차는 약 {e}미터예요.',
    listed=lambda items: (lambda s: f'지도에 {s}{josa(s, "이", "가")} 있어요.')(', '.join(ko_object(i) for i in items)),
    explored='구역 탐색을 마쳤어요.',
    arrived='도착했어요.',
    other=lambda t: f'완료: {t}.',
    closer=lambda what: f'{_obj(what, "이", "가")} 보이는 것 같아요. 가까이 가서 확인할게요.',
    yielding=lambda what: '보행자에게 길을 양보하고 있어요.' if what == 'person' else
                          f'{_obj(what, "이", "가")} 지나가길 기다리고 있어요.',
    resuming='길이 비었어요. 다시 출발할게요.',
)
TEMPLATES = {'en': EN, 'vi': VI, 'ko': KO}

# known failure messages from the mission executor / map agent, so they are not read out in English
FAILURES = [
    (re.compile(r'unknown object id\(s\): (\d+), (\d+)'),
     {'en': 'Object {0} or {1} is not on the map.', 'vi': 'Trên bản đồ không có vật số {0} hoặc số {1}.',
      'ko': '{0}번이나 {1}번 물체는 지도에 없어요.'}),
    (re.compile(r'object (\d+) is not on the map'),
     {'en': 'Object {0} is not on the map.', 'vi': 'Trên bản đồ không có vật số {0}.', 'ko': '{0}번 물체는 지도에 없어요.'}),
    (re.compile(r'cannot reach (\(.+?\))'),
     {'en': 'I cannot reach {0}.', 'vi': 'Mình không đi tới được {0}.', 'ko': '{0} 지점까지 갈 수 없어요.'}),
    (re.compile(r'map agent not available'),
     {'en': 'The map agent is not responding.', 'vi': 'Bản đồ đang không phản hồi.', 'ko': '지도 에이전트가 응답하지 않아요.'}),
]


STATUS = re.compile(r'^(.+?)(?: at \((-?[\d.]+), (-?[\d.]+)\))?; (\d+) objects on the map, (\d+) frontiers left$')


def _doing_vi(desc):
    if desc == 'idle':
        return 'rảnh'
    if desc == 'exploring':
        return 'khám phá khu vực'
    m = re.match(r'searching for (.+)$', desc)
    if m:
        return 'tìm ' + vi_object(m.group(1).strip())
    m = re.match(r'going to object #(\d+)$', desc)
    if m:
        return f'đi tới vật số {m.group(1)}'
    m = re.match(r'going to (\(.+\))$', desc)
    return f'đi tới {m.group(1)}' if m else desc


def _doing_ko(desc):
    if desc == 'idle':
        return '대기'
    if desc == 'exploring':
        return '구역을 탐색하는'
    m = re.match(r'searching for (.+)$', desc)
    if m:
        return _obj(m.group(1).strip(), '을', '를') + ' 찾는'
    m = re.match(r'going to object #(\d+)$', desc)
    if m:
        return f'{m.group(1)}번 물체로 가는'
    m = re.match(r'going to (\(.+\))$', desc)
    return f'{m.group(1)}로 가는' if m else desc


def status_speech(m, lang):
    desc, x, y, n_obj, n_front = m.groups()
    if lang == 'ko':
        where = f' 현재 위치는 ({x}, {y})입니다.' if x is not None else ''
        return f'지금은 {_doing_ko(desc)} 중이에요.{where} 지도에 물체가 {n_obj}개 있고, 탐색할 곳이 {n_front}군데 남았어요.'
    if lang == 'vi':
        where = f', ở vị trí ({x}, {y})' if x is not None else ''
        return f'Mình đang {_doing_vi(desc)}{where}. Trên bản đồ có {n_obj} vật, còn {n_front} vùng chưa khám phá.'
    where = f' at ({x}, {y})' if x is not None else ''
    return f'I am {desc}{where}. There are {n_obj} objects on the map and {n_front} frontiers left to explore.'


def event_speech(ev, lang='en'):
    kind, text = ev.get('event'), ev.get('text', '')
    s = TEMPLATES.get(lang, EN)
    if kind == 'found':
        m = re.search(r'found the (.+?) \(#(\d+)\)', text)
        return s['found'](m.group(1) if m else 'target', _distance(text), _progress(ev.get('progress'), lang))
    if kind == 'skipped':
        m = re.match(r'(.+) was not found$', text)
        return s['skipped'](m.group(1).strip()) if m else s['failed'](text)
    if kind == 'failed':
        if 'nothing found' in text:
            return s['nothing']
        if 'time limit' in text:
            return s['timeout']
        for pattern, says in FAILURES:
            m = pattern.search(text)
            if m:
                return says.get(lang, says['en']).format(*m.groups())
        return s['failed'](text)
    if kind == 'done':
        if text == 'stopped':
            return None                                     # 'Stopping.' is said at once by the coordinator
        m = re.match(r'([\d.]+) m apart \(gap [\d.]+ m, \+-([\d.]+) m\)', text)
        if m:
            return s['apart'](m.group(1), m.group(2))
        items = re.findall(r'#\d+ (\w+ \w+) at \(', text)
        if items:
            return s['listed'](items)
        if text == 'nothing confirmed on the map yet':
            return s['empty']
        if text.startswith('time limit'):
            return s['explore_limit']
        if text.startswith('exploration finished'):
            return s['explored']
        if text.startswith('arrived'):
            return s['arrived']
        m = STATUS.match(text)
        if m:
            return status_speech(m, lang)
        return s['other'](text)
    if kind == 'info':
        if 'going closer to confirm' in text:
            m = re.search(r'possible (.+?) \(#', text)
            return s['closer'](m.group(1).strip()) if m else None
        m = re.match(r'yielding to moving (\w+)', text)
        if m:
            return s['yielding'](m.group(1))
        if 'resuming' in text:
            return s['resuming']
    return None
