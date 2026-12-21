"""Ground-robot onboard navigation: the coordinator assigns tasks and answers only when a robot asks.

Owner workflow (2026-12-06): the AI understands the command and gives each robot a task; the robot stores it and
drives itself (NUC module + PX4 + CA) with no AI in the loop; only when it hits a problem it cannot solve does it ask
back (a nav.request event), and then the AI answers with the next task.
"""
import json
import logging
import math
from types import SimpleNamespace

from .harness.registry import GROUND

log = logging.getLogger(__name__)

MAX_GAP_CHECKS = 3          # gap checks per robot per team run, then home
STUCK_RETRIES = 2            # re-plan from where it is this many times, then go home

TEXT = dict(
    en=dict(assign='{ids}: explore on your own with onboard navigation, then return home. '
                   'I only step in when a robot asks.',
            none='No ground robot can take an exploration task now: {why}.',
            ask='{r} asks: {kind} ({reason}).',
            retry='{r} is stuck: re-plan from where it is and try another direction (attempt {n}/{m}).',
            home_stuck='{r} stayed stuck after {m} re-plans: return home.',
            home_done='{r} finished exploring: return home.',
            home_frontier='{r} has nothing left to explore: return home.{ai}',
            home_battery='{r} battery is low: return home.',
            home_reached='{r} is home.',
            hold='{r} reported a fault ({reason}): hold and let the operator check.',
            gap='{r} asks to check gap {g} ({why}) [{n}/{m}].{ai}', gap_done='{r} checked gap {g}: exploring from there.',
            team_done='Team exploration finished: all robots are home.',
            info='{r}: {reason}'),
    vi=dict(assign='{ids}: tự khám phá bằng điều hướng trên xe rồi về điểm xuất phát. '
                   'Mình chỉ can thiệp khi xe hỏi.',
            none='Không xe mặt đất nào nhận được nhiệm vụ khám phá lúc này: {why}.',
            ask='{r} hỏi: {kind} ({reason}).',
            retry='{r} bị kẹt: lập lại đường từ chỗ đang đứng, thử hướng khác (lần {n}/{m}).',
            home_stuck='{r} vẫn kẹt sau {m} lần lập lại đường: về nhà.',
            home_done='{r} đã khám phá xong: về nhà.',
            home_frontier='{r} không còn chỗ để khám phá: về nhà.{ai}',
            home_battery='{r} sắp hết pin: về nhà.',
            home_reached='{r} đã về tới nhà.',
            hold='{r} báo lỗi ({reason}): giữ yên để người vận hành kiểm tra.',
            gap='{r} đi kiểm tra khe hở {g} ({why}) [{n}/{m}].{ai}', gap_done='{r} đã kiểm tra khe hở {g}: khám phá tiếp từ đó.',
            team_done='Khám phá của đội đã xong: tất cả robot đã về nhà.',
            info='{r}: {reason}'),
    ko=dict(assign='{ids}: 탑재 내비게이션으로 스스로 탐색한 뒤 복귀하세요. 로봇이 요청할 때만 개입합니다.',
            none='지금 탐색 작업을 맡을 지상 로봇이 없습니다: {why}.',
            ask='{r} 요청: {kind} ({reason}).',
            retry='{r} 정체: 현재 위치에서 경로를 다시 세우고 다른 방향을 시도합니다 ({n}/{m}).',
            home_stuck='{r} {m}번 재계획 후에도 정체: 복귀합니다.',
            home_done='{r} 탐색 완료: 복귀합니다.',
            home_frontier='{r} 더 탐색할 곳이 없음: 복귀합니다.{ai}',
            home_battery='{r} 배터리 부족: 복귀합니다.',
            home_reached='{r} 복귀 완료.',
            hold='{r} 오류 보고 ({reason}): 정지하고 운영자가 확인합니다.',
            gap='{r} 틈 {g} 확인 ({why}) [{n}/{m}].{ai}', gap_done='{r} 틈 {g} 확인 완료: 거기서부터 탐색합니다.',
            team_done='팀 탐색 완료: 모든 로봇이 복귀했습니다.',
            info='{r}: {reason}'),
)


def _t(lang, key, **kw):
    return TEXT.get(lang, TEXT['en'])[key].format(**{'ai': '', **kw})


def ground_team(st):
    """Ground robots and no UAV: an understood "scout / explore this area" means onboard exploration
    (UAV teams keep the area-scout planner). The words are understood by the team NLU, not listed here."""
    types = {r['vehicle_type'] for r in st.robots.values()}
    return bool(types & set(GROUND)) and 'uav' not in types


def assign(sess, st, h, lang, only=None):
    """-> (outcome, reply, goal). One explore proposal per ground robot (or the named ones) that may take it."""
    sess.nav_asks = {}
    ids, why = [], []
    for rid, r in st.robots.items():
        if r['vehicle_type'] not in GROUND or (only and rid not in only):
            continue
        h.step('read', 'get_robot', f"{rid}: online={r['online']} battery={r['battery_pct']}")
        c = h.call('explore', {'robot_id': rid}, _t(lang, 'assign', ids=rid))
        (ids if c.ok else why).append(rid if c.ok else f'{rid} {c.code}')
    if not only:                                  # a new team run: forget the last one's gap checks and homecomings
        sess.gap_checks, sess.home, sess.explorers = {}, set(), set()
        sess.team_done = False
    else:
        for rid in only:
            getattr(sess, 'gap_checks', {}).pop(rid, None)
            getattr(sess, 'home', set()).discard(rid)
    sess.explorers = set(getattr(sess, 'explorers', ())) | set(ids)
    sess.gap_checks, sess.home = getattr(sess, 'gap_checks', {}), getattr(sess, 'home', set())
    goal = SimpleNamespace(name='explore', args={'robots': ids}, constraints={})
    if not ids:
        return 'refuse', _t(lang, 'none', why=', '.join(why) or '-'), goal
    return 'call', _t(lang, 'assign', ids=', '.join(ids)), goal


GAP_SCHEMA = {'type': 'object', 'required': ['action', 'why'],
              'properties': {'action': {'enum': ['check_gap', 'return_home']}, 'gap': {'type': 'string'},
                             'why': {'type': 'string'}}}
GAP_PROMPT = '''You help one self-driving ground robot decide what to do when it has nothing left to explore.
Robot: {rid}
Its own map: {free_m2} m2 free, {frontier_m} m of unexplored frontier, bounds x {min_x}..{max_x}, y {min_y}..{max_y} (metres).
Open gaps in its map (gap opening width, distance from the robot):
id | x | y | width_m | dist_m | reason
{table}
Gap checks used: {n}/{m}.
Rule: a gap wider than the robot with a plausible route deserves one look; closed walls (short frontier, no wide gaps) mean done; prefer the nearest worthwhile gap.
Answer with JSON: action "check_gap" plus the gap id (one of the ids above), or action "return_home"; and a short why.'''


def _json(text, kind):
    try:
        v = json.loads(text) if isinstance(text, str) else text
    except ValueError:
        return kind()
    return v if isinstance(v, kind) else kind()


def _finite(g):
    try:
        return all(math.isfinite(float(g[k])) for k in ('x', 'y', 'width_m'))
    except (KeyError, TypeError, ValueError):
        return False


REVIEW_TIMEOUT_S = 8        # the coordinator holds its store lock during the call: a hung Ollama must not freeze it


def _why(out):
    """The model's reason as one short line for the chat. Untrusted text: shown only, never fed into a prompt."""
    w = out.get('why') if isinstance(out, dict) else None
    w = ' '.join(w.split())[:160] if isinstance(w, str) else ''
    return f' AI: {w}' if w else ''


def _review(llm, rid, gaps, info, n):
    """-> (the chosen gap dict or None to go home, the model's why as a chat suffix). None: no gaps, no LLM, or the LLM
    fails / answers anything but one of the gap ids."""
    if not gaps or llm is None:
        return None, ''
    table = '\n'.join(f"{g['id']} | {g.get('x')} | {g.get('y')} | {g.get('width_m')} | {g.get('dist_m')} | {g.get('reason', '')}" for g in gaps)
    msg = GAP_PROMPT.format(rid=rid, table=table, n=n, m=MAX_GAP_CHECKS, **{
        k: info.get(k, '?') for k in ('free_m2', 'frontier_m', 'min_x', 'min_y', 'max_x', 'max_y')})
    try:
        out = llm([{'role': 'user', 'content': msg}], GAP_SCHEMA, timeout=REVIEW_TIMEOUT_S)
    except Exception as exc:          # ollama down / timeout: go home as before
        log.warning('gap review failed: %r', exc)
        return None, ''
    ai = _why(out)
    if not isinstance(out, dict) or out.get('action') not in ('check_gap', 'return_home'):
        return None, ''
    if out['action'] == 'return_home':
        return None, ai
    g = next((g for g in gaps if g['id'] == out.get('gap')), None)
    return g, (ai if g else '')


def answer(sess, h, ev, lang, llm=None):
    """A robot asked (nav.request). -> (outcome, reply). Decides the next task; nothing here steers."""
    rid, a = ev.get('robot_id', ''), ev.get('attributes') or {}
    kind, reason, task = str(a.get('kind', '')), str(a.get('reason', '')).strip() or '-', str(a.get('task_kind', ''))
    asks = getattr(sess, 'nav_asks', None)
    if asks is None:
        asks = sess.nav_asks = {}
    if not (kind == 'done' and task == 'return_home'):       # a robot that gets a new task is no longer home
        getattr(sess, 'home', set()).discard(rid)
    h.step('read', 'nav.request', _t(lang, 'ask', r=rid, kind=kind, reason=reason))

    def go(tool, key, **kw):
        msg = _t(lang, key, r=rid, **kw)
        c = h.call(tool, {'robot_id': rid}, msg)
        return ('call' if c.ok else 'info'), msg if c.ok else f'{msg} ({c.code})'

    if kind == 'stuck':
        asks[rid] = asks.get(rid, 0) + 1
        if asks[rid] <= STUCK_RETRIES:
            return go('explore', 'retry', n=asks[rid], m=STUCK_RETRIES)
        return go('return_home', 'home_stuck', m=STUCK_RETRIES)
    if kind == 'done':
        if task == 'return_home':
            home = sess.home = getattr(sess, 'home', set()) | {rid}
            msg = _t(lang, 'home_reached', r=rid)
            if getattr(sess, 'explorers', None) and sess.explorers <= home and not getattr(sess, 'team_done', False):
                sess.team_done = True
                msg += ' ' + _t(lang, 'team_done')
            return 'info', msg
        if task == 'goto':                       # a gap check arrived: explore from there (the web puts a sector at the gap)
            g = str(a.get('gap_id', '')).strip()
            c = h.call('explore', dict(robot_id=rid, **({'after_gap': g} if g else {})), _t(lang, 'gap_done', r=rid, g=g or '-'))
            return ('call' if c.ok else 'info'), _t(lang, 'gap_done', r=rid, g=g or '-') + ('' if c.ok else f' ({c.code})')
        return go('return_home', 'home_done')
    if kind == 'decide':
        checks = sess.gap_checks = getattr(sess, 'gap_checks', {})
        n = checks.get(rid, 0)
        gap, ai = _review(llm, rid, [g for g in _json(a.get('gaps'), list) if isinstance(g, dict) and g.get('id') and _finite(g)], _json(a.get('map'), dict), n) \
            if n < MAX_GAP_CHECKS else (None, '')
        if gap is not None:
            try:
                x, y = float(gap['x']), float(gap['y'])
            except (KeyError, TypeError, ValueError):
                gap = None
        if gap is not None:
            msg = _t(lang, 'gap', r=rid, g=gap['id'], why=gap.get('reason') or '-', n=n + 1, m=MAX_GAP_CHECKS, ai=ai)
            c = h.call('check_gap', dict(robot_id=rid, gap_id=gap['id'], x=x, y=y), msg)
            if c.ok:
                checks[rid] = n + 1
            return ('call' if c.ok else 'info'), msg if c.ok else f'{msg} ({c.code})'
        return go('return_home', 'home_frontier', ai=ai)
    if kind == 'battery':
        return go('return_home', 'home_battery')
    if kind == 'error':
        return go('hold', 'hold', reason=reason)
    return 'info', _t(lang, 'info', r=rid, reason=reason)
