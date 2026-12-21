"""Training data for the team NLU: templates x slot fillers x {vi, en, ko}, typo / no-diacritic noise, negation and
multi-act sentences. Rows: {text, lang, kind, acts, spans [[s, e, TAG]], shape}. Any sentence equal to a sealed row is
skipped (the sealed texts are only compared, never used to write templates).

  cd coordinator && PYTHONPATH=. python3 -m training.team.generate --n 50000 --seed 0 --out ~/.local/state/orgcs-coordinator/data/team_v1
"""
import argparse
import json
import random
import re
import unicodedata
from pathlib import Path

LANGS = ('vi', 'en', 'ko')
SEALED = Path(__file__).resolve().parent / 'sealed'
HANGUL = re.compile('[가-힣]')
DIGIT_BATCHIM = {'0': 1, '1': 1, '2': 0, '3': 1, '4': 0, '5': 0, '6': 1, '7': 1, '8': 1, '9': 0}

# ---------------------------------------------------------------- slot vocabularies
TYPE = dict(
    vi=['drone', 'drone', 'flycam', 'máy bay', 'uav', 'xe', 'xe', 'xe mặt đất', 'ugv', 'chó robot', 'chó robot',
        'robot 4 chân', 'robot bốn chân'],
    en=['drone', 'drone', 'UAV', 'quadcopter', 'car', 'car', 'rover', 'UGV', 'robot dog', 'robot dog', 'quadruped',
        'dog robot'],
    ko=['드론', '드론', '무인기', '무인차', '자동차', '차', '차', '로봇개', '로봇개', '로봇 개', '4족 로봇', 'UGV'])
ROLE = dict(vi=['trinh sát', 'tiếp tế', 'tiếp cận'], en=['scout', 'scouts', 'supply', 'approach'],
            ko=['정찰', '보급', '접근'])
ROLE_NOUN = dict(vi=['', 'robot ', 'con ', 'bên ', 'đội '], en=['', '', 'the ', 'the '], ko=[''])
ROLE_AFTER = dict(vi=[''], en=['', ' robot', ' unit'], ko=['', ' 로봇', ' 로봇', '조'])
TEAM = dict(vi=['cả đội', 'cả đội', 'tất cả', 'tất cả robot', 'toàn đội', 'hết'],
            en=['all robots', 'everyone', 'the whole team', 'the team', 'every robot', 'all'],
            ko=['전원', '전체', '모두', '팀 전체', '전체 로봇'])
TARGET = dict(vi=['nạn nhân', 'nạn nhân', 'nạn nhân đó', 'người bị nạn', 'người', 'đối tượng', 'mục tiêu',
                  'người bị thương', 'em bé', 'đứa trẻ', 'cụ già', 'người mất tích', 'người bị kẹt', 'người sống sót',
                  'công nhân', 'lính cứu hỏa', 'người đuối nước', 'người leo núi', 'người bất tỉnh', 'nhóm người',
                  'chiếc xe bị lật', 'chiếc ô tô', 'xe tải', 'xe máy', 'chiếc xuồng', 'con thuyền', 'con chó', 'con bò',
                  'căn nhà sập', 'mái nhà', 'cây cầu', 'đám cháy', 'cột khói', 'chỗ rò khí', 'đống đổ nát', 'chỗ sạt lở',
                  'cái balo', 'áo phao', 'túi y tế', 'thùng hàng', 'chiếc điện thoại', 'mũ bảo hiểm', 'tín hiệu cầu cứu',
                  'lối vào', 'lối ra', 'cầu thang', 'cánh cửa', 'cổng chính', 'cái cây đổ'],
              en=['victim', 'the victim', 'the person', 'person', 'the target', 'the casualty', 'target',
                  'the injured person', 'the child', 'the baby', 'the elderly man', 'the missing person', 'the trapped worker',
                  'the survivor', 'the survivors', 'the firefighter', 'the drowning person', 'the hiker', 'the unconscious man',
                  'the group of people', 'the overturned car', 'the car', 'the truck', 'the motorbike', 'the boat', 'the dog',
                  'the collapsed house', 'the roof', 'the bridge', 'the fire', 'the smoke', 'the gas leak', 'the debris',
                  'the landslide', 'the backpack', 'the life jacket', 'the medical kit', 'the crate', 'the phone',
                  'the helmet', 'the distress signal', 'the entrance', 'the exit', 'the stairs', 'the door', 'the main gate',
                  'the fallen tree'],
              ko=['피해자', '피해자', '사람', '구조 대상', '목표', '대상', '요구조자', '부상자', '아이', '아기', '노인',
                  '실종자', '갇힌 작업자', '생존자', '소방관', '익수자', '등산객', '의식 없는 사람', '사람들', '전복된 차',
                  '자동차', '트럭', '오토바이', '보트', '개', '무너진 집', '지붕', '다리', '화재 현장', '연기', '가스 누출 지점',
                  '잔해', '산사태 지점', '배낭', '구명조끼', '구급상자', '상자', '휴대폰', '헬멧', '구조 신호', '입구', '출구',
                  '계단', '문', '정문', '쓰러진 나무'])
AREA = dict(vi=['khu này', 'khu này', 'khu vực này', 'vùng này', 'khu vực đã vẽ', 'vùng đã vẽ', 'khu vực tìm kiếm',
                'khu vực', 'quanh đây', 'xung quanh', 'khu quanh đây', 'hành lang này', 'phòng này', 'chỗ này',
                'khu nhà sập', 'tòa nhà đổ', 'bờ sông', 'bãi đỗ xe', 'khu rừng', 'đường hầm', 'nhà kho', 'tầng 2',
                'khu bị ngập', 'sườn đồi', 'khu công trường', 'bãi biển', 'cánh đồng', 'khu dân cư', 'nhà máy'],
            en=['this area', 'the area', 'the area', 'the drawn area', 'the search area', 'this zone', 'the zone',
                'the marked area', 'around here', 'here', 'this corridor', 'this room', 'this place', 'the surroundings',
                'the collapsed building', 'the riverbank', 'the parking lot', 'the forest', 'the tunnel', 'the warehouse',
                'the second floor', 'the flooded zone', 'the hillside', 'the construction site', 'the beach', 'the field',
                'the neighborhood', 'the factory'],
            ko=['이 구역', '이 구역', '이 지역', '구역', '이곳', '그 구역', '수색 구역', '여기', '주변', '이 복도', '이 방', '이 근처',
                '붕괴된 건물', '강가', '주차장', '숲', '터널', '창고', '2층', '침수 지역', '언덕', '공사 현장', '해변', '들판',
                '주거 지역', '공장'])
AREA_NAMED = dict(vi=['khu {}', 'vùng {}', 'khu vực {}'], en=['area {}', 'zone {}', 'sector {}'],
                  ko=['{} 구역', '{}구역', '{} 지역'])
ID_PREFIX_ROBOT = ['uav', 'uav', 'ugv', 'ugv', 'qd', 'dog', 'robot', 'drone']
ID_PREFIX_TARGET = ['victim', 'victim', 'det', 'person', 'target']
CLASSIFIER = dict(vi=['', '', 'con ', 'chiếc '], en=['', '', 'the ', 'the '], ko=[''])
PREFIX = dict(vi=['', '', '', '', 'làm ơn ', 'nhờ ', 'ê ', 'này ', 'alo ', 'mình muốn ', 'cho mình ', 'khẩn cấp, ',
                  'có động đất rồi, ', 'lũ đang lên, ', 'ưu tiên cao: ', 'ngay bây giờ ', 'tình huống khẩn: '],
              en=['', '', '', '', 'please ', 'hey ', 'ok ', 'could you ', 'can you ', 'i want to ', 'um ', 'urgent: ',
                  'after the earthquake, ', 'the flood is rising, ', 'priority one: ', 'right now ', 'emergency, '],
              ko=['', '', '', '', '저기 ', '야 ', '부탁해 ', '자 ', '일단 ', '긴급, ', '지진 났어, ', '물이 차오르고 있어, ',
                  '최우선으로 ', '지금 당장 '])
SUFFIX = dict(vi=['', '', '', ' đi', ' nhé', ' giúp mình', ' ngay', ' nha', ' đi nào', ' gấp'],
              en=['', '', '', '', ' please', ' now', ' asap', ' pls', ' thanks'],
              ko=['', '', '', ' 좀', ' 지금', ' 빨리', ' 부탁해', ' 어서'])


def number(rng, lo, hi, nd=4):
    return f'{rng.uniform(lo, hi):.{nd}f}'


def plain(text):
    """Strip Latin diacritics one character at a time (length-preserving, so spans stay valid); Hangul untouched."""
    out = []
    for ch in text:
        if HANGUL.match(ch):
            out.append(ch)
            continue
        ch = 'd' if ch == 'đ' else ('D' if ch == 'Đ' else ch)
        base = unicodedata.normalize('NFD', ch)[0]
        out.append(base)
    return ''.join(out)


class Fill:
    """Random slot fillers for one language. Every method returns a list of (text, tag-or-None) pieces."""

    def __init__(self, rng, lang):
        self.rng, self.lang = rng, lang

    def c(self, xs):
        return self.rng.choice(xs)

    def rid(self):
        if self.rng.random() < .45:                      # ids a real team is likely to have
            s = self.c(['uav-001', 'uav-001', 'uav-002', 'ugv-001', 'ugv-001', 'ugv-002', 'qd-001', 'qd-001', 'dog-001'])
            return s.upper() if self.rng.random() < .06 else s
        n = self.rng.choice([1, 1, 1, 2, 2, 3, 4, 5, 7, 12])
        s = f'{self.c(ID_PREFIX_ROBOT)}-{n:03d}' if self.rng.random() < .7 else f'{self.c(ID_PREFIX_ROBOT)}-{n}'
        return s.upper() if self.rng.random() < .06 else s

    def tid(self):
        if self.rng.random() < .45:
            return self.c(['victim-1', 'victim-1', 'victim-2', 'det-1', 'det-2', 'person-1'])
        return f'{self.c(ID_PREFIX_TARGET)}-{self.rng.choice([1, 1, 2, 3, 4, 7, 12])}'

    def type_(self):
        return [(self.c(CLASSIFIER[self.lang]), None), (self.c(TYPE[self.lang]), 'TYPE')]

    def role(self):
        l = self.lang
        return [(self.c(ROLE_NOUN[l]), None), (self.c(ROLE[l]), 'ROLE'), (self.c(ROLE_AFTER[l]), None)]

    def team(self):
        return [(self.c(TEAM[self.lang]), 'TEAM')]

    def R(self):
        r = self.rng.random()
        if r < .32:
            return [(self.rid(), 'ROBOT')]
        if r < .58:
            return self.type_()
        if r < .74:
            return self.role()
        if r < .80:
            return self.type_() + [(' ', None), (self.rid(), 'ROBOT')]
        if r < .90:
            return self.team()
        return self.type_() + [(' ', None)] + self.role()[1:2]      # "xe tiếp tế": type + role

    def M(self):
        return self.team()

    def A(self):
        if self.rng.random() < .2:
            return [(self.c(AREA_NAMED[self.lang]).format(self.c('ABCD')), 'AREA')]
        return [(self.c(AREA[self.lang]), 'AREA')]

    def T(self):
        if self.rng.random() < .35:
            return [(self.tid(), 'TARGET')]
        return [(self.c(TARGET[self.lang]), 'TARGET')]

    def C(self):
        lat, lon = number(self.rng, 8, 22), number(self.rng, 102, 110)
        form = self.rng.choice(['{a}, {b}', '{a}, {b}', '{a} {b}', '({a}, {b})', '{a},{b}', 'lat {a} lon {b}'])
        out, pos = [], 0
        for m in re.finditer(r'\{([ab])\}', form):
            out.append((form[pos:m.start()], None))
            out.append((lat, 'LAT') if m.group(1) == 'a' else (lon, 'LON'))
            pos = m.end()
        out.append((form[pos:], None))
        return out

    def G(self):
        return self.C() if self.rng.random() < .3 else self.T()


def batchim(text, rng):
    c = text.rstrip(')').rstrip()[-1:]
    if HANGUL.match(c):
        return (ord(c) - 0xAC00) % 28 != 0
    if c in DIGIT_BATCHIM:
        return bool(DIGIT_BATCHIM[c])
    return rng.random() < .5


def render(rng, template, fill):
    """Fill {R} {M} {A} {T} {C} {G} slots (ko particles: {R:이/가}, {T:에게|한테}); -> (text, spans)."""
    text, spans, pos = '', [], 0
    for m in re.finditer(r'\{([RMATCG])(?::([^}]*))?\}', template):
        text += template[pos:m.start()]
        pieces = getattr(fill, m.group(1))()
        for piece, tag in pieces:
            if tag:
                spans.append([len(text), len(text) + len(piece), tag])
            text += piece
        part = m.group(2)
        if part:
            if '/' in part:
                a, b = part.split('/')
                text += a if batchim(text, rng) else b
            else:
                text += rng.choice(part.split('|'))
        pos = m.end()
    return text + template[pos:], spans


def clause(rng, lang, table, act):
    return render(rng, rng.choice(table[act][lang]), Fill(rng, lang))


# ---------------------------------------------------------------- templates: ACT[lang] -> list
T = {}
T['scout_area'] = dict(
    vi=['{R} quét {A}', '{R} trinh sát {A}', '{R} bay quét {A}', 'cho {R} đi quét {A}', 'bảo {R} khảo sát {A}',
        '{R} tuần tra {A}', '{R} đi tìm kiếm {A}', '{R} kiểm tra {A}', 'điều {R} đi trinh sát {A}', 'quét {A}',
        'bay kiểm tra hiện trường {A}', '{R} khảo sát thiệt hại {A}', '{R} quét nhiệt {A}', 'rà {A} một lượt',
        'trinh sát {A}', 'cho {R} rà soát {A}', '{R} thám sát {A}', '{R} bay một vòng {A}', '{R} lục soát {A}',
        '{R} khám phá {A}', 'cho {R} đi khám phá {A}', 'khám phá {A}', '{R} đi xem {A}', 'đi xem {A} đi',
        '{R} đi dò {A}', 'cho {R} dò {A}', '{R} chạy một vòng {A}', 'lập bản đồ {A}', '{R} vẽ bản đồ {A}',
        '{R} đi khảo sát {A}', 'đi một vòng {A} rồi về', '{R} tự khám phá đi', 'đi khám phá đi', 'khám phá đi',
        'đi xem xung quanh đi', '{R} đi xem xung quanh', 'cho {R} đi thăm dò {A}'],
    en=['{R} scout {A}', '{R} sweep {A}', 'get {R} to scout {A}', 'send {R} to search {A}', '{R} survey {A}',
        '{R} patrol {A}', 'have {R} scan {A}', 'scout {A}', 'search {A}', 'tell {R} to fly over {A}',
        'let {R} cover {A}', '{R} go look around {A}', 'sweep {A} with {R}', 'launch {R} to search {A}', '{R} assess the damage in {A}', 'do a recon of {A}', '{R} fly a recon over {A}',
        'get eyes on {A}', '{R} check {A} for hazards',
        'explore {A}', '{R} explore {A}', 'can you explore {A}', 'discover {A}', 'go check around {A}', 'look around {A}',
        '{R} check out {A}', 'map {A}', '{R} map {A}', 'wander around {A}', '{R} roam {A}', 'take a look around {A}',
        'go explore', '{R} go explore', 'explore', 'look around', 'go check around', 'go see what is {A}',
        'have {R} explore {A} and come back'],
    ko=['{R:이/가} {A:을/를} 정찰해', '{R} {A} 수색해줘', '{R:은/는} {A} 탐색해', '{A} 정찰 해줘 {R}', '{R} {A} 정찰하러 가',
        '{R:을/를} 보내서 {A} 정찰시켜', '{A:을/를} {R:이/가} 훑어봐', '{A} 정찰', '{R:은/는} {A:을/를} 둘러봐',
        '{R} {A} 살펴봐', '{A} 수색 {R}', '{A} 탐험해', '{R} {A} 돌아다녀봐', '{A} 지도 만들어줘',
        '{R:이/가} {A:을/를} 한번 둘러봐줘', '{R} {A} 탐사해', '탐색 시작해', '{R} 탐색해', '둘러보고 와', '{A} 확인하고 와'])
T['go_to'] = dict(
    vi=['{R} tới {G}', '{R} đi tới {G}', 'cho {R} đến {G}', 'gửi {R} tới {G}', '{R} chạy tới {G}',
        'đưa {R} đến chỗ {G}', '{R} di chuyển đến {G}', '{R} tiếp cận {G}', 'cho {R} áp sát {G}', '{R} đến kiểm tra {G}',
        '{R} tới chỗ {G} ngay', 'cử {R} tới {G}', 'điều {R} tới {G} ngay', '{R} lại gần {G}',
        '{R} tiến tới {G}', 'bảo {R} qua {G}', 'cho {R} tới chỗ {G}', 'phái {R} đến {G}', '{R} bay tới {G}',
        '{R} đến {G} đi', 'cho {R} chạy qua {G}'],
    en=['{R} go to {G}', 'send {R} to {G}', 'move {R} to {G}', 'get {R} over to {G}', '{R} head to {G}',
        'drive {R} to {G}', 'have {R} approach {G}', 'dispatch {R} to {G}', '{R} to {G}', 'bring {R} to {G}',
        'direct {R} towards {G}', '{R} get close to {G}', 'have {R} check on {G}', 'move {R} next to {G}',
        'get {R} over to {G} fast', 'tell {R} to go to {G}', 'navigate {R} to {G}', '{R} fly to {G}',
        'route {R} to {G}'],
    ko=['{R:을/를} {G:에게|한테} 보내', '{R} {G:으로/로} 이동', '{R:이/가} {G:에게|한테} 가', '{R} {G} 쪽으로 가줘',
        '{R:을/를} {G} 있는 곳으로 보내줘', '{R:은/는} {G:한테} 접근해', '{R} {G:으로/로} 출동', '{R:을/를} {G:으로/로} 이동시켜',
        '{R} {G:에게|한테} 가라', '{R:은/는} {G:으로/로} 가', '{G:으로/로} {R} 보내', '{R} {G:에게|한테} 접근해서 확인해', '{R:을/를} {G} 옆으로 보내'])
T['hold'] = dict(
    vi=['{R} giữ nguyên vị trí', '{R} giữ vị trí', '{R} đứng yên', 'cho {R} đứng yên đó', '{R} chờ ở đó',
        '{R} đợi tại chỗ', '{R} hover tại chỗ', 'giữ vị trí', '{R} ở yên đó', 'cho {R} lơ lửng tại chỗ',
        '{R} chờ lệnh tại chỗ'],
    en=['{R} hold position', 'hold position {R}', '{R} stay put', '{R} hover here', 'tell {R} to wait there',
        '{R} loiter', '{R} stay where you are', 'keep {R} in place', 'have {R} hold', '{R} wait here',
        'hold'],
    ko=['{R:은/는} 제자리에서 대기', '{R} 그 자리에서 기다려', '{R:은/는} 가만히 있어', '{R} 호버링해', '{R} 대기해',
        '{R:을/를} 대기시켜', '{R} 제자리 유지', '{R:은/는} 그 자리에 있어', '제자리 대기 {R}', '{R:을/를} 가만히 둬'])
T['return_home'] = dict(
    vi=['{R} về nhà', '{R} quay về', '{R} quay về điểm xuất phát', 'cho {R} về căn cứ', '{R} trở về nhà',
        '{R} rút về', 'thu {R} về', 'cho {R} về nhà đi', '{R} bay về chỗ xuất phát', '{R} về lại điểm cất cánh',
        'gọi {R} về nhà', '{R} hồi hương', '{R} pin yếu rồi về đi', 'hủy nhiệm vụ cho {R} về', '{R} về sạc pin'],
    en=['{R} return home', '{R} go home', 'send {R} back to base', 'bring {R} home', '{R} come back', '{R} rtl',
        '{R} return to launch', 'have {R} fly home', '{R} head back to base', 'return {R} to the start point',
        '{R} back to home', '{R} battery is low, come home', 'abort and bring {R} back', '{R} head home to recharge'],
    ko=['{R:을/를} 복귀시켜', '{R} 귀환', '{R:은/는} 집으로 돌아와', '{R} 베이스로 돌아와', '{R} 출발점으로 복귀해',
        '{R:을/를} 귀환시켜', '{R:은/는} 복귀', '{R:은/는} 홈으로 가', '{R} 복귀해', '{R} 돌아와', '{R} 배터리 부족, 복귀해'])
T['takeoff'] = dict(
    vi=['{R} cất cánh', 'cho {R} cất cánh', '{R} bay lên', 'cho {R} bay lên đi', 'phóng {R} lên', 'cất cánh {R}',
        '{R} lên độ cao chờ lệnh', 'cho {R} cất cánh ngay', 'drone cất cánh', 'cho {R} lên trời', '{R} bay lên cao', 'đưa {R} lên không trung', '{R} rời mặt đất', 'nâng {R} lên 30 mét', 'kích hoạt {R} bay lên'],
    en=['{R} take off', 'take off {R}', 'launch {R}', 'get {R} airborne', '{R} lift off', 'have {R} take off and hover',
        'put {R} in the air', 'take off now', 'send {R} up', '{R} go up', 'get {R} up in the air', '{R} climb to altitude', 'lift {R} off the ground', 'raise {R} into the air', 'fly {R} up'],
    ko=['{R} 이륙해', '{R:을/를} 이륙시켜', '{R} 띄워', '{R} 날려', '{R} 이륙 준비하고 떠', '이륙해', '{R} 하늘로 올려', '{R} 위로 띄워', '{R} 고도 올려', '{R} 날아올라'])
T['land'] = dict(
    vi=['{R} hạ cánh', 'cho {R} hạ cánh', '{R} đáp xuống', 'cho {R} đáp xuống đi', 'hạ cánh {R}', '{R} hạ cánh tại chỗ',
        'cho {R} xuống đất', 'hạ cánh khẩn cấp {R}', 'cho {R} hạ xuống', '{R} đậu xuống', 'đưa {R} xuống', 'cho {R} đáp xuống chỗ trống', '{R} hạ cánh xuống bãi', '{R} xuống mặt đất đi'],
    en=['{R} land', 'land {R}', 'bring {R} down', '{R} touch down', 'put {R} on the ground', '{R} land where you are',
        'land now', 'set {R} down', '{R} come down', 'get {R} on the ground', '{R} descend and land', 'park {R} on the ground', 'touch {R} down over there'],
    ko=['{R} 착륙해', '{R:을/를} 착륙시켜', '{R} 내려', '{R} 그 자리에 착륙', '착륙해', '{R} 땅에 내려놔', '{R} 내려앉아', '{R} 아래로 내려와', '{R} 지상에 착륙시켜'])
T['pause_mission'] = dict(
    vi=['{R} tạm dừng nhiệm vụ', 'cho {R} tạm dừng', 'tạm dừng {R}', 'tạm ngưng nhiệm vụ của {R}', '{R} dừng tạm một chút',
        'tạm dừng nhiệm vụ', 'cho {M} tạm dừng', 'cho {R} khoan làm nhiệm vụ', '{R} ngưng nhiệm vụ một lúc', 'treo nhiệm vụ của {R}', '{R} tạm nghỉ chờ lệnh'],
    en=['{R} pause the mission', 'pause {R}', 'pause the mission', '{R} pause for a moment', 'put {R} on pause',
        'suspend the mission of {R}', 'pause {M}', 'hold off the mission for {R}', 'put the mission of {R} on hold', 'freeze the mission of {R} for now', '{R} take a pause'],
    ko=['{R} 임무 일시정지', '{R:을/를} 잠시 멈춰', '임무 일시정지', '{R} 잠깐 멈춰', '{M} 일시정지', '{R} 임무 잠시 보류해', '{R} 잠깐 쉬어'])
T['resume_mission'] = dict(
    vi=['{R} tiếp tục nhiệm vụ', 'cho {R} chạy tiếp', 'tiếp tục nhiệm vụ', '{R} làm tiếp nhiệm vụ', 'cho {M} tiếp tục',
        '{R} đi tiếp đi', 'cho {R} làm lại từ chỗ dừng', '{R} tiếp tục từ chỗ đang dừng', 'cho {R} chạy lại nhiệm vụ', '{R} bắt đầu lại đi'],
    en=['{R} resume the mission', 'resume {R}', 'resume the mission', '{R} carry on', 'continue the mission {R}',
        'unpause {R}', 'resume {M}', '{R} pick up where you left off', 'restart the paused mission on {R}', 'let {R} go on with the mission', '{R} keep going with the job'],
    ko=['{R} 임무 재개', '{R} 계속 진행해', '임무 재개', '{R:을/를} 다시 출발시켜', '{M} 재개', '{R} 멈춘 곳부터 다시 해', '{R} 하던 거 계속해'])
T['orbit'] = dict(
    vi=['{R} bay vòng quanh {G}', 'cho {R} lượn quanh {G}', '{R} quan sát quanh {G}', '{R} bay quanh {G} để quan sát',
        'cho {R} đi một vòng quanh {G}', '{R} khoanh vùng quanh {G}', 'lượn vòng trên {G}'],
    en=['{R} orbit {G}', '{R} circle around {G}', 'circle {G} with {R}', 'have {R} orbit {G}', '{R} loiter around {G}',
        'keep circling {G}', '{R} fly circles over {G}'],
    ko=['{R} {G} 주위를 선회해', '{R} {G} 주변을 돌아', '{G} 위를 선회해', '{R:이/가} {G} 주위를 돌면서 관찰해'])
T['spiral_search'] = dict(
    vi=['{R} tìm kiếm xoắn ốc quanh {G}', 'cho {R} bay xoắn ốc từ {G}', '{R} tìm kiếm mở rộng quanh {G}',
        'tìm xoắn ốc quanh {G}', '{R} lượn xoắn ốc tìm người quanh {G}', 'cho {R} dò xoắn ốc từ chỗ thấy lần cuối {G}'],
    en=['{R} spiral search around {G}', 'do an expanding square search from {G}', '{R} search in a spiral from {G}',
        'spiral out from {G}', '{R} run an expanding search around {G}', 'search outward from {G} with {R}'],
    ko=['{R} {G} 주변 나선형 수색', '{G}에서 확장 수색해', '{R} {G}부터 나선형으로 수색해', '{G} 중심으로 나선 수색'])
T['patrol'] = dict(
    vi=['{R} tuần tra viền {A}', 'cho {R} đi tuần quanh {A}', '{R} canh gác {A}', '{R} tuần tra quanh {A} vài vòng',
        'đi tuần {A}', '{R} chạy tuần tra quanh {A}', 'cho {R} canh vòng ngoài {A}'],
    en=['{R} patrol the edge of {A}', '{R} patrol around {A}', 'guard {A} with {R}', '{R} walk the boundary of {A}',
        'patrol {A}', 'have {R} guard the perimeter of {A}', '{R} do laps around {A}'],
    ko=['{R} {A} 경계 순찰', '{R} {A} 둘레를 순찰해', '{A} 순찰해', '{R:이/가} {A} 외곽을 경계해', '{R} {A} 주변 순찰'])
T['deliver'] = dict(
    vi=['{R} mang đồ tiếp tế tới {G}', 'cho {R} chở túi y tế đến {G}', '{R} giao nước cho {G}', 'mang thuốc tới {G}',
        '{R} đưa áo phao tới {G}', 'cho {R} tiếp tế {G}', '{R} chở đồ cứu trợ tới {G}', 'gửi đồ ăn cho {G} bằng {R}'],
    en=['{R} deliver supplies to {G}', '{R} bring the medical kit to {G}', 'take water to {G}', 'send supplies to {G}',
        '{R} drop the life jacket at {G}', 'have {R} resupply {G}', '{R} carry the first aid kit to {G}',
        'deliver food to {G} with {R}'],
    ko=['{R} {G:에게|한테} 보급품 전달해', '{R} {G:에게|한테} 구급상자 가져가', '{G:에게|한테} 물 갖다줘', '{R} {G:에게|한테} 구명조끼 전달',
        '{G:에게|한테} 보급품 보내'])
T['triage'] = dict(
    vi=['phân loại nạn nhân', 'mỗi nạn nhân cử một xe', 'chia robot cho các nạn nhân', 'phân công robot tới từng người bị nạn',
        'cử robot gần nhất tới từng nạn nhân', 'mỗi người một robot', 'xử lý tất cả nạn nhân'],
    en=['triage the victims', 'assign a robot to each victim', 'send the nearest robot to every survivor',
        'one robot per casualty', 'split the robots among the victims', 'handle all the victims'],
    ko=['피해자 분류해', '피해자마다 로봇 한 대씩 보내', '각 생존자에게 가장 가까운 로봇 보내', '로봇을 피해자별로 배정해'])
T['perimeter'] = dict(
    vi=['lập vành đai quanh {A}', 'chia nhau tuần tra viền {A}', 'cả đội canh vòng ngoài {A}', 'bao vây {A}',
        'phong tỏa {A}', 'các robot chia viền {A} ra tuần tra', 'vây quanh {A}', 'lập vòng vây {A}', 'khoanh vùng an toàn quanh {A}', 'cả đội đứng canh xung quanh {A}', 'giăng vòng bảo vệ quanh {A}'],
    en=['set up a perimeter around {A}', 'split the perimeter of {A}', 'secure the perimeter of {A}', 'cordon off {A}',
        'all robots guard the boundary of {A}', 'surround {A}', 'ring {A} with robots', 'put a cordon around {A}', 'encircle {A}', 'secure {A} from all sides'],
    ko=['{A} 주변에 경계선 설정해', '{A} 경계를 나눠서 순찰해', '{A} 봉쇄해', '{A} 외곽 경계 맡아', '{A} 둘러싸', '{A} 포위해'])
T['list_detections'] = dict(
    vi=['liệt kê các phát hiện', 'danh sách phát hiện', 'cho mình xem các phát hiện', 'đã phát hiện được gì rồi',
        'đã tìm thấy gì chưa', 'cho xem danh sách phát hiện', 'báo các đối tượng đã phát hiện', 'phát hiện được gì',
        'liệt kê hết những gì đã thấy', 'xem danh sách các phát hiện đi', 'tìm thấy bao nhiêu nạn nhân rồi',
        'có thấy người nào chưa'],
    en=['list detections', 'show the detections', 'what have we detected', 'what did the robots find',
        'give me the detection list', 'any detections so far', 'list everything found', 'show what was found',
        'detections list', 'report detections', 'how many victims have we found', 'did anyone spot a person'],
    ko=['탐지된 거 알려줘', '탐지 목록 알려줘', '발견한 거 있어?', '지금까지 발견한 목록', '탐지 결과 보여줘', '발견된 목록 보여줘',
        '탐지 목록', '뭐 발견했어?', '발견 현황 알려줘'])
T['status'] = dict(
    vi=['trạng thái {R}', '{R} đang làm gì', 'báo cáo tình hình {R}', 'tình hình {M} thế nào', '{R} sao rồi',
        'cho mình xem trạng thái {R}', 'trạng thái {M}', '{R} đang ở đâu', 'tình hình hiện tại ra sao',
        'báo trạng thái đi', '{R} ổn không', '{R} còn bao nhiêu pin', 'pin của {R} thế nào', '{R} còn chạy được bao lâu'],
    en=['status of {R}', 'what is {R} doing', 'status report {R}', 'how is {M} doing', 'how are {M}',
        'where is {R}', 'report status', 'team status', '{R} status', 'give me a status update',
        'what is {R} up to', 'battery of {R}', 'how much battery does {R} have', 'how long can {R} keep going'],
    ko=['{R} 상태 알려줘', '{R:은/는} 지금 뭐 해?', '{R} 상황 보고해', '{M} 상태 어때?', '{R:은/는} 어때?', '상태 보고',
        '{R:은/는} 어디야?', '팀 상태 알려줘', '{R} 보고해', '{R} 배터리 얼마나 남았어?'])
T['rescue'] = dict(
    vi=['giải cứu {A}', 'bắt đầu giải cứu', 'cứu hộ {A}', 'cứu người ở {A}', 'tìm và cứu nạn nhân trong {A}',
        'giải cứu {T}', 'triển khai cứu hộ', 'cứu {T} đi', 'tiến hành giải cứu', 'mở chiến dịch cứu hộ {A}',
        'cứu hộ đi', 'tìm kiếm người bị nạn', 'tìm kiếm người bị nạn {A}', 'khám phá xung quanh và tìm người bị nạn',
        'tìm nạn nhân trong {A}', 'tìm người mất tích ở {A}', 'tìm và cứu người sống sót {A}',
        'đi tìm người bị kẹt {A}', 'triển khai tìm kiếm cứu nạn {A}', 'quét {A} tìm người bị nạn', 'khám phá {A} và tìm nạn nhân'],
    en=['start the rescue', 'rescue {A}', 'run a rescue for {T}', 'search and rescue in {A}', 'begin rescue',
        'rescue {T}', 'launch rescue operation {A}', 'rescue mission {A}', 'go rescue', 'start SAR in {A}',
        'rescue the people in {A}', 'search for survivors in {A}', 'find the victims',
        'explore around and search for victims', 'find the missing hiker', 'search {A} for trapped people',
        'search and rescue the people in {A}', 'scan {A} for survivors', 'find anyone who needs help in {A}'],
    ko=['{A} 구조 시작해', '{T:을/를} 구출해', '구조 시작', '{A}에서 사람 구조해', '구조 작전 시작', '{T} 구조해줘',
        '구조해', '{A} 구조 작전', '{T:을/를} 구조하자', '{A}에서 생존자 수색해', '피해자 찾아', '{A} 실종자 찾아줘',
        '주변 탐색하고 피해자 찾아', '{A}에서 갇힌 사람 찾아'])
T['regroup'] = dict(
    vi=['tập hợp tại {G}', 'tập hợp ở {G}', '{M} tập hợp tại {G}', 'tập trung về {G}', '{M} tập trung tại {G}',
        'tập hợp về chỗ {G}', 'cho {M} tập hợp ở {G}', 'tập kết tại {G}', 'về {G} tập hợp'],
    en=['regroup at {G}', 'regroup on {G}', '{M} gather at {G}', 'rally on {G}', '{M} regroup around {G}',
        'everyone meet at {G}', 'gather at {G}', 'assemble at {G}', 'all units rally to {G}'],
    ko=['{G} 쪽으로 집결', '{G:에} 모여', '{M} {G:에} 집결해', '{G:에} 모여라', '{M:은/는} {G} 있는 곳에 집결해', '집결해 {G}',
        '{G:에} 집합', '{M} {G} 쪽으로 모여'])
T['recall'] = dict(
    vi=['thu hồi {M}', 'thu hồi', 'triệu hồi {M}', 'gọi {M} về', 'thu hồi hết', 'thu hồi toàn bộ', 'triệu hồi hết',
        'gọi hết về đi', 'thu hồi lực lượng'],
    en=['recall {M}', 'recall', 'call {M} back', 'recall everyone', 'call back {M}', 'recall all units',
        'pull {M} back', 'bring everybody back'],
    ko=['{M:을/를} 회수해', '{M} 전부 회수', '{M:을/를} 불러들여', '회수 명령', '{M} 회수', '다 회수해', '전부 불러들여'])

CANCEL = dict(
    vi=['đừng gửi {TY}', 'hủy đi', 'thôi đừng làm nữa', 'khoan đã đừng gửi', 'bỏ lệnh đó đi', 'đừng cho {TY} đi nữa',
        'hủy lệnh', 'thôi bỏ đi', 'đừng gửi {TY} nữa', 'khoan, hủy', 'không cần làm nữa đâu', 'đừng đưa {TY} đi'],
    en=["don't send the {TY}", 'cancel that', 'never mind', 'do not move the {TY}', 'scrap that', 'abort that',
        "don't send {TY}", 'forget it', "don't do that", 'cancel the order', 'cancel it', "don't move the {TY}"],
    ko=['{TY} 보내지 마', '취소해줘', '그만둬', '하지 마', '{TY} 움직이지 마', '명령 취소', '없던 걸로 해', '보내지 마',
        '{TY} 가지 마', '취소'])
NEG_REPLACE = dict(
    vi=['đừng gửi {TY}, cho {R} tới {T}', 'không phải {TY}, cho {R} tới {G}', 'đừng dùng {TY}, gửi {R} đến {G}',
        'không cần {TY}, {R} đi tới {T}', 'đừng cho {TY} đi, cho {R} đến {G}'],
    en=["don't send the {TY}, send {R} to {T}", 'not the {TY}, send {R} to {G}', "don't use the {TY}, send {R} to {G}",
        "skip the {TY}, {R} go to {T}", "no {TY}, have {R} go to {G}"],
    ko=['{TY} 말고 {R:을/를} {G:에게|한테} 보내', '{TY} 말고 {R:이/가} {G:으로/로} 가', '{TY} 대신 {R:을/를} {G:에게|한테} 보내',
        '{TY}는 빼고 {R} {G:으로/로} 이동'])
STOP = dict(
    vi=['dừng lại', 'dừng tất cả', 'dừng ngay', 'ngừng lại', 'dừng hết đi', 'dừng khẩn cấp', 'dung lai', 'dừng lại hết'],
    en=['stop', 'stop all robots', 'halt', 'stop everything', 'stop now', 'emergency stop', 'halt all', 'freeze'],
    ko=['멈춰', '전부 멈춰', '정지', '모두 정지', '당장 멈춰', '비상 정지', '다 멈춰', '그만 멈춰'])
YES = dict(vi=['ok', 'đồng ý', 'gửi đi', 'có', 'được', 'ừ', 'vâng', 'xác nhận', 'ok gửi', 'duyệt', 'làm đi'],
           en=['yes', 'ok', 'okay', 'confirm', 'go ahead', 'do it', 'yep', 'sure', 'send it', 'approved', 'yeah'],
           ko=['응', '네', '예', '좋아', '확인', '보내', '그래', '진행해', '승인', '그렇게 해'])
NO = dict(vi=['không', 'hủy', 'thôi', 'không cần', 'bỏ qua', 'không gửi', 'thôi khỏi', 'không đồng ý'],
          en=['no', 'nope', 'cancel', 'no thanks', 'do not send', 'reject', 'not now', 'negative'],
          ko=['아니', '아니요', '취소', '싫어', '보내지 마', '안 돼', '아니야', '거절'])
CHAT = dict(
    vi=['hôm nay thời tiết thế nào', 'kể chuyện cười đi', 'bạn là ai', '2 cộng 2 bằng mấy', 'xin chào', 'cảm ơn nhé',
        'hát một bài đi', 'giờ là mấy giờ', 'dịch giúp mình câu này sang tiếng Anh', 'chụp ảnh giúp mình',
        'viết email cho sếp', 'món phở ngon ở đâu', 'bạn có khoẻ không', 'thủ đô nước Pháp là gì', 'tắt máy tính đi',
        'bắn mục tiêu đi', 'nhả hàng xuống', 'ăn gì tối nay', 'tên bạn là gì', 'bật nhạc lên'],
    en=['what is the weather today', 'tell me a joke', 'who are you', 'what is 2 plus 2', 'hello there', 'thank you',
        'sing a song', 'what time is it', 'translate this to French', 'take a photo', 'write an email to my boss',
        'where can I find good pizza', 'how are you', 'what is the capital of France', 'turn off the computer',
        'fire at the target', 'drop the payload', 'what should I eat tonight', 'play some music', 'good morning'],
    ko=['오늘 날씨 어때?', '농담 해줘', '너 누구야', '2 더하기 2는?', '안녕', '고마워', '노래 불러줘', '지금 몇 시야',
        '이거 영어로 번역해줘', '사진 찍어줘', '상사에게 이메일 써줘', '맛집 추천해줘', '잘 지냈어?', '프랑스 수도가 어디야',
        '컴퓨터 꺼줘', '목표를 사격해', '화물 투하해', '저녁 뭐 먹지', '음악 틀어줘', '좋은 아침'])
CLARIFY = dict(
    vi=['đi', 'làm đi', 'chạy', 'làm cái đó', 'cho nó chạy nhanh lên', 'đến đó đi', 'làm tiếp đi', 'cái đó đó',
        'đi chỗ kia', 'bay đi', 'làm như lúc nãy', 'tiếp tục', '{R}', '{R} đi', '{R} ơi', 'alo {R}', 'cho {R} làm đi',
        '{R} làm gì đó đi'],
    en=['do it', 'go there', 'move', 'fly', 'that one', 'the same as before', 'continue', 'do the thing', 'go now',
        'just go', 'over there', '{R}', '{R} go', 'hey {R}', '{R} do something', 'make {R} move', '{R} do that',
        'now {R}'],
    ko=['해', '가봐', '움직여', '그거', '저쪽으로', '아까처럼', '계속해', '해줘', '날아', '그냥 가', '{R}', '{R} 가', '{R}야',
        '{R} 뭐라도 해', '{R:이/가} 해줘', '{R} 움직여봐'])

ACT_KIND = {'scout_area': 'task', 'go_to': 'task', 'hold': 'task', 'return_home': 'task', 'list_detections': 'task',
            'takeoff': 'task', 'land': 'task', 'pause_mission': 'task', 'resume_mission': 'task', 'orbit': 'task',
            'spiral_search': 'task', 'patrol': 'task', 'deliver': 'task',
            'rescue': 'skill', 'regroup': 'skill', 'recall': 'skill', 'triage': 'skill', 'perimeter': 'skill'}
LINK = dict(vi=[' rồi ', ', sau đó ', ' xong ', ', rồi ', ' xong rồi '],
            en=[' then ', ', then ', ' and then ', ', after that ', ' and after that '],
            ko=[', 그다음 ', ', 그리고 ', ' 그 후에 ', ' 그다음에 '])
MULTI_ACTS = ('scout_area', 'go_to', 'hold', 'return_home', 'takeoff', 'land', 'orbit', 'deliver')
SHAPES = {'scout_area': 11, 'go_to': 15, 'hold': 6, 'return_home': 8, 'list_detections': 4, 'rescue': 9,
          'takeoff': 4, 'land': 4, 'pause_mission': 3, 'resume_mission': 3, 'orbit': 4, 'spiral_search': 4,
          'patrol': 4, 'deliver': 5, 'triage': 3, 'perimeter': 3,
          'regroup': 5, 'recall': 5, 'multi': 11, 'status': 6, 'stop': 4, 'cancel': 3, 'neg_replace': 3,
          'refuse': 7, 'clarify': 5, 'yes': 2, 'no': 2}


def ko_link(rng, text):
    """Korean first clause: '...해' -> '...하고' ; otherwise a ', 그다음' connector."""
    if text.endswith('해') and rng.random() < .6:
        return text[:-1] + '하고', ' '
    return text, rng.choice(LINK['ko'])


def cat(rng, lang, parts):
    text, spans = '', []
    for t, sp in parts:
        spans += [[s + len(text), e + len(text), g] for s, e, g in sp]
        text += t
    return text, spans


def make(shape, rng, lang):
    fill = Fill(rng, lang)
    row = dict(acts=[], spans=[], shape=shape)
    if shape in T and shape != 'status':
        text, spans = clause(rng, lang, T, shape)
        return dict(row, text=text, spans=spans, kind=ACT_KIND[shape], acts=[shape])
    if shape == 'status':
        text, spans = clause(rng, lang, T, 'status')
        return dict(row, text=text, spans=spans, kind='status')
    if shape == 'multi':
        a, b = rng.sample(MULTI_ACTS, 2) if rng.random() < .8 else (rng.choice(MULTI_ACTS),) * 2
        (t1, s1), (t2, s2) = clause(rng, lang, T, a), clause(rng, lang, T, b)
        link = rng.choice(LINK[lang])
        if lang == 'ko':
            t1, link = ko_link(rng, t1)
        text, spans = cat(rng, lang, [(t1, s1), (link, []), (t2, s2)])
        return dict(row, text=text, spans=spans, kind='task', acts=sorted({a, b}))
    if shape in ('stop', 'yes', 'no', 'refuse'):
        table = dict(stop=STOP, yes=YES, no=NO, refuse=CHAT)[shape]
        return dict(row, text=rng.choice(table[lang]), kind=shape)
    if shape == 'clarify':
        text, spans = render(rng, rng.choice(CLARIFY[lang]), fill)
        return dict(row, text=text, spans=spans, kind='clarify')
    if shape == 'cancel':
        text, _ = render(rng, rng.choice(CANCEL[lang]).replace('{TY}', rng.choice(TYPE[lang])), fill)
        return dict(row, text=text, kind='cancel')
    if shape == 'neg_replace':
        t = rng.choice(NEG_REPLACE[lang]).replace('{TY}', rng.choice(TYPE[lang]))
        text, spans = render(rng, t, fill)
        return dict(row, text=text, spans=spans, kind='task', acts=['go_to'])
    raise ValueError(shape)


def typo(row, rng):
    """Swap two neighbouring letters inside one word outside every span (length and offsets unchanged)."""
    words = [m for m in re.finditer(r'[^\W\d_]{4,}', row['text'])
             if not any(m.start() < e and s < m.end() for s, e, _ in row['spans'])]
    if not words:
        return
    m = rng.choice(words)
    i = rng.randrange(m.start() + 1, m.end() - 2)
    t = row['text']
    row['text'] = t[:i] + t[i + 1] + t[i] + t[i + 2:]


def norm(t):
    return ' '.join(re.sub(r'[^\w\s]', ' ', plain(t).lower()).split())


def sealed_texts():
    out = set()
    for f in SEALED.glob('*.jsonl'):
        out |= {norm(json.loads(l)['text']) for l in open(f, encoding='utf-8') if l.strip()}
    return out


def decorate(row, rng, lang):
    """Prefix / suffix / casing / punctuation / typo / no-diacritics noise; spans are shifted, never lost."""
    pre = rng.choice(PREFIX[lang]) if row['kind'] not in ('stop', 'yes', 'no') or rng.random() < .3 else ''
    suf = rng.choice(SUFFIX[lang]) if row['kind'] not in ('stop', 'yes', 'no', 'refuse') else ''
    row['text'] = pre + row['text'] + suf
    row['spans'] = [[s + len(pre), e + len(pre), t] for s, e, t in row['spans']]
    if lang != 'ko' and rng.random() < .25:
        t = row['text']
        row['text'] = t[0].upper() + t[1:]
    if rng.random() < .22:
        row['text'] += rng.choice(['.', '!', '?', '...'])
    if lang != 'ko' and rng.random() < .07:
        typo(row, rng)
    if lang == 'vi' and rng.random() < .22:
        row['text'] = plain(row['text'])
    return row


SLOTS = {'ROBOT': 'R', 'TEAM': 'M', 'AREA': 'A', 'TARGET': 'T'}      # registry placeholder -> this generator's slot


def registry_phrases():
    """Sentence templates declared by the harness tools (coordinator/orgcs_coordinator/harness/tools/*.py), converted to
    this generator's slot syntax: {tool: {lang: [template]}}. Same shape as T, so `clause(rng, lang, T, act)` accepts it.
    Not wired into generate() yet: v2 needs its labels first (V2_LABELS.md), then retraining."""
    import sys
    sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
    from orgcs_coordinator.harness import REGISTRY
    out = {}
    for name, tool in REGISTRY.items():
        out[name] = {lang: [re.sub(r'\{([A-Z]+)\}', lambda m: '{%s}' % SLOTS[m.group(1)], p) for p in tool.phrases.get(lang, [])]
                     for lang in LANGS}
    return out


def generate(n, seed=0):
    rng, sealed, rows = random.Random(seed), sealed_texts(), []
    names, weights = list(SHAPES), list(SHAPES.values())
    while len(rows) < n:
        lang = rng.choice(LANGS)
        row = decorate(make(rng.choices(names, weights)[0], rng, lang), rng, lang)
        row['lang'] = lang
        if norm(row['text']) in sealed:
            continue
        rows.append(row)
    return rows


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--n', type=int, default=50000)
    ap.add_argument('--seed', type=int, default=0)
    ap.add_argument('--out', required=True)
    a = ap.parse_args()
    rows = generate(a.n, a.seed)
    cut = int(.9 * len(rows))
    out = Path(a.out).expanduser()
    out.mkdir(parents=True, exist_ok=True)
    for name, part in (('train', rows[:cut]), ('val', rows[cut:])):
        with open(out / f'{name}.jsonl', 'w', encoding='utf-8') as f:
            f.writelines(json.dumps(r, ensure_ascii=False) + '\n' for r in part)
    print(json.dumps(dict(train=cut, val=len(rows) - cut)))


if __name__ == '__main__':
    main()
