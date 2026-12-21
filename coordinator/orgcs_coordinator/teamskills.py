"""Team skills on top of the harness tools (proposals only, nothing steers):

triage    - several people found: each gets the nearest free ground robot (minimum total ETA, one robot per person).
perimeter - split the drawn area's boundary between the available robots; each patrols its own stretch.
"""
from .harness.core import why_not
from .harness.geo import eta
from .harness.patterns import split_ring
from .harness.registry import GROUND
from .harness.tools import REGISTRY
from .planner.hungarian import hungarian
from .planner.planner import PERSON
from .team.tools import valid_area

TEXT = dict(
    en=dict(triage='{n} people, {k} ground robots: each person gets the nearest free robot (lowest total ETA).',
            pair='{r} goes to {t}: ETA {s:.0f} s ({d:.0f} m).', no_people='No person detected yet: nothing to triage.',
            no_ground='No ground robot is free to send.', left='{n} people still wait for a free robot.',
            perimeter='{k} robots split the boundary of the area: each patrols its own stretch twice.',
            need_area='Draw the area first: its boundary is what gets patrolled.', no_robot='No robot can patrol now.'),
    vi=dict(triage='{n} người, {k} robot mặt đất: mỗi người được robot rảnh gần nhất (tổng ETA nhỏ nhất).',
            pair='{r} tới {t}: ETA {s:.0f} s ({d:.0f} m).', no_people='Chưa phát hiện người nào: chưa có gì để phân loại.',
            no_ground='Không còn robot mặt đất rảnh để cử.', left='Còn {n} người chờ robot rảnh.',
            perimeter='{k} robot chia nhau viền khu vực: mỗi robot tuần tra đoạn của mình 2 lượt.',
            need_area='Hãy vẽ khu vực trước: viền khu vực là đường tuần tra.', no_robot='Không robot nào tuần tra được lúc này.'),
    ko=dict(triage='{n}명, 지상 로봇 {k}대: 각 사람에게 가장 가까운 로봇을 배정합니다 (총 ETA 최소).',
            pair='{r} → {t}: ETA {s:.0f}초 ({d:.0f} m).', no_people='아직 사람이 탐지되지 않았습니다.',
            no_ground='보낼 수 있는 지상 로봇이 없습니다.', left='{n}명이 로봇을 기다립니다.',
            perimeter='로봇 {k}대가 구역 경계를 나눠 각자 두 바퀴 순찰합니다.',
            need_area='먼저 구역을 그려주세요: 그 경계를 순찰합니다.', no_robot='지금 순찰할 수 있는 로봇이 없습니다.'),
)


def _t(lang, key, **kw):
    return TEXT.get(lang, TEXT['en'])[key].format(**kw)


def triage(st, h, lang):
    people = [d for d in st.detections if str(d.get('label', '')).lower() in PERSON]
    if not people:
        return 'answer', _t(lang, 'no_people')
    robots = [r for rid, r in st.robots.items()
              if r['vehicle_type'] in GROUND and not why_not(st, REGISTRY['go_to'], rid) and eta(st, r, 0, 0) is not None]
    if not robots:
        return 'refuse', _t(lang, 'no_ground')
    cost = [[eta(st, r, d['lat'], d['lon'])[1] for d in people] for r in robots]
    h.step('skill', 'triage', _t(lang, 'triage', n=len(people), k=len(robots)))
    lines = []
    for i, j in sorted(hungarian(cost)):
        r, d = robots[i], people[j]
        dist, secs = eta(st, r, d['lat'], d['lon'])
        msg = _t(lang, 'pair', r=r['robot_id'], t=d['id'], s=secs, d=dist)
        if h.call('go_to', {'robot_id': r['robot_id'], 'target': f"detection:{d['id']}"}, msg).ok:
            lines.append(msg)
    if len(people) > len(robots):
        lines.append(_t(lang, 'left', n=len(people) - len(robots)))
    return ('call' if h.proposals else 'refuse'), ' '.join([_t(lang, 'triage', n=len(people), k=len(robots))] + lines)


def perimeter(st, h, lang):
    if not valid_area(st.area):
        return 'clarify', _t(lang, 'need_area')
    robots = [rid for rid in st.robots if not why_not(st, REGISTRY['patrol'], rid)]
    if not robots:
        return 'refuse', _t(lang, 'no_robot')
    stretches = split_ring(st.area, min(len(robots), len(st.area)))
    h.step('skill', 'perimeter', _t(lang, 'perimeter', k=len(stretches)))
    for rid, seg in zip(robots, stretches):
        path = seg + seg[::-1][1:] + seg[1:]          # there, back and there again: two passes over its stretch
        h.call('patrol', {'robot_id': rid, 'area': st.area, 'laps': 2, 'path': path}, _t(lang, 'perimeter', k=len(stretches)))
    return ('call' if h.proposals else 'refuse'), _t(lang, 'perimeter', k=len(stretches))


def run(name, st, h, lang):
    return {'triage': triage, 'perimeter': perimeter}[name](st, h, lang)
