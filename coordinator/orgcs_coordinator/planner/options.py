"""Change M: up to three plan options for one goal command.

Plan A is the default plan (what the planner proposed). Plans B/C re-run the same goal on a sandboxed deep copy of the
session taken before the default plan ran, with a different robot subset (the goal's `only` constraint). Nothing is
invented: each option holds the proposals the planner really produced; options that produce nothing, or the same
(tool, robot) set as an earlier option, are dropped. Choosing B/C makes that sandbox the live session (Agent._select)."""
import copy

from ..harness import Harness
from ..harness.geo import centroid, eta, resolve_target
from ..harness.registry import ToolError
from .planner import ACTIVE_STATES, GROUND, Planner

GOALS = ('rescue', 'search', 'regroup', 'recall', 'respond')
MAX_EXTRA = 2
LOW_BATTERY_PCT = 30.
ID_STEP = 100                                       # sandbox k numbers its proposals/nodes from base + k*ID_STEP: no id clashes
T = dict(
    en=dict(a='Default plan: the planner picks the robots', ground='Ground robots only ({n})', air='UAV scouts only ({n})',
            near='Nearest robot only ({r})', all_='Every ready robot'),
    vi=dict(a='Kế hoạch mặc định: planner chọn robot', ground='Chỉ robot mặt đất ({n})', air='Chỉ UAV trinh sát ({n})',
            near='Chỉ robot gần nhất ({r})', all_='Mọi robot sẵn sàng'),
    ko=dict(a='기본 계획: 플래너가 로봇을 선택', ground='지상 로봇만 ({n})', air='UAV 정찰만 ({n})',
            near='가장 가까운 로봇만 ({r})', all_='준비된 모든 로봇'))


def _inside(poly, lat, lon):
    """Ray casting, polygon as [[lat, lon], ...]."""
    ins = False
    for i, (a, b) in enumerate(poly):
        c, d = poly[i - 1]
        if (b > lon) != (d > lon) and lat < (c - a) * (lon - b) / (d - b) + a:
            ins = not ins
    return ins


def _target(st, p):
    """(lat, lon) a proposal sends its robot to, or None."""
    a = p['args']
    if p['tool'] in ('scout_area', 'survey_area') and a.get('area'):
        return centroid(a['area'])
    if p['tool'] == 'go_to' and a.get('target'):
        try:
            t = resolve_target(st, a['target'])
        except ToolError:
            return None
        return t['lat'], t['lon']
    return None


def _finish_times(st, props):
    """Seconds until each proposal's robot reaches its target, or None if unknown.
    Own leg = route length / cruise speed (go_to with an A* path: path_m; else straight line to the target, or to
    the area centroid for scout/survey: harness.geo.eta = distance / cfg.speeds[type]). A proposal that waits on
    others (`after`) starts when they finish. hold takes 0 s; return_home has no known home point -> unknown.
    Sweeping the area after arrival is not counted."""
    by, done = {p['id']: p for p in props}, {}

    def fin(p, seen=()):
        if p['id'] in done:
            return done[p['id']]
        r = st.robots.get(p['robot_id'])
        if p['tool'] == 'hold':
            own = 0.
        elif p['tool'] == 'go_to' and r and p['args'].get('path_m') and p['robot_id'] and r['vehicle_type'] in GROUND:
            own = p['args']['path_m'] / st.cfg.speeds.get(r['vehicle_type'], 1.0)
        else:
            t = _target(st, p)
            e = eta(st, r, *t) if r and t else None
            own = e[1] if e else None
        wait = [fin(by[a], seen + (p['id'],)) for a in p['after'] if a in by and a not in seen]
        done[p['id']] = None if own is None or None in wait else own + max(wait, default=0.)
        return done[p['id']]
    return [fin(p) for p in props]


def est_time(st, props):
    """Plan time = the longest robot finish time; 0 (unknown) when any leg cannot be computed."""
    ts = _finish_times(st, props)
    return 0. if not ts or None in ts else round(max(ts), 1)


def risk(st, props, goal):
    """-> (low|medium|high, why). Derived from the robot state the request carried:
    offline robot = high; battery < 30 % or unknown, robot mid-mission (would be interrupted), target outside the
    area, or a single robot on a rescue/search = medium; otherwise low."""
    flags, rids = [], sorted({p['robot_id'] for p in props})
    for rid in rids:
        r = st.robots[rid]
        if not r['online']:
            flags.append(('high', f'{rid} offline'))
        if r['battery_pct'] is None:
            flags.append(('medium', f'{rid} battery unknown'))
        elif r['battery_pct'] < LOW_BATTERY_PCT:
            flags.append(('medium', f"{rid} battery {r['battery_pct']:g}%"))
        if r['mission_state'] in ACTIVE_STATES:
            flags.append(('medium', f'{rid} is mid-mission and would be interrupted'))
    if len(st.area) >= 3:
        for p in props:
            t = _target(st, p) if p['tool'] == 'go_to' else None
            if t and not _inside(st.area, *t):
                flags.append(('medium', f"target of {p['robot_id']} is outside the area"))
    if len(rids) == 1 and goal.name in ('rescue', 'search'):
        flags.append(('medium', 'one robot only, no backup'))
    level = 'high' if any(f[0] == 'high' for f in flags) else 'medium' if flags else 'low'
    return level, '; '.join(dict.fromkeys(f[1] for f in flags)) or 'robots online, battery >= 30 %, none busy'


def confidence(source, pred, n_robots, n_default):
    """-> (value, basis). Understanding confidence = team-NLU kind probability (source 'nlu'), times the coverage
    min(1, robots in this plan / robots in Plan A) because a smaller plan covers less of the goal. Any other reading
    (LLM, parser) has no probability: -1."""
    if source == 'nlu' and pred and pred.get('kind_p') is not None:
        cov = min(1., n_robots / max(n_default, 1))
        return round(float(pred['kind_p']) * cov, 3), f"NLU kind probability {pred['kind_p']:.2f} x coverage {cov:.2f}"
    return -1., 'LLM reading, no probability' if source == 'llm' else 'rule parser, no probability'


def _sig(props):
    return frozenset((p['tool'], p['robot_id']) for p in props)


def _variants(st, goal, cons, lang):
    """(key, label, robot ids): subsets that make sense for this team. Needs >= 2 usable robots; skipped when the
    user already limited the robots ('only')."""
    t = T.get(lang, T['en'])
    usable = [r for r in st.robots.values() if r['online'] and (r['battery_pct'] is None or r['battery_pct'] >= LOW_BATTERY_PCT)]
    if len(usable) < 2 or cons.get('only'):
        return []
    uav = [r['robot_id'] for r in usable if r['vehicle_type'] == 'uav']
    gnd = [r['robot_id'] for r in usable if r['vehicle_type'] in GROUND]
    out = []
    if uav and gnd:
        out += [('ground', t['ground'].format(n=len(gnd)), gnd), ('air', t['air'].format(n=len(uav)), uav)]
    pt = _goal_point(goal)
    if pt:
        near = min((r for r in usable if r['lat'] is not None), key=lambda r: eta(st, r, *pt)[0], default=None)
        if near:
            out.append(('near', t['near'].format(r=near['robot_id']), [near['robot_id']]))
    if len(usable) > 2 or not (uav and gnd):
        out.append(('all', t['all_'], [r['robot_id'] for r in usable]))
    return out


def _goal_point(goal):
    a = goal.args
    if a.get('point'):
        return tuple(a['point'])
    if a.get('target'):
        return a['target']['lat'], a['target']['lon']
    if a.get('targets'):
        return a['targets'][0]['lat'], a['targets'][0]['lon']
    if a.get('area'):
        return centroid(a['area'])
    return None


def build(agent, snap, sess, st, goal, cons, h, pl, source, pred, reply):
    """-> public option dicts ([] when no real alternative). Stores the private parts in sess.options."""
    sess.options, sess.options_pub = {}, []
    if snap is None or goal is None or goal.name not in GOALS or not h.proposals:
        return []
    lang = st.lang
    plans = [dict(key='a', summary=T.get(lang, T['en'])['a'], sandbox=None, proposals=list(h.proposals),
                  superseded=list(pl.superseded), reply=reply)]
    sigs = {_sig(h.proposals)}
    for key, label, ids in _variants(st, goal, cons, lang):
        if len(plans) > MAX_EXTRA:
            break
        k = len(plans)
        sb = copy.deepcopy(snap)
        sb._p, sb._n, sb._g = (max(x, y) + k * ID_STEP for x, y in ((sb._p, sess._p), (sb._n, sess._n), (sb._g, sess._g)))
        pts = list(goal.args.get('area') or []) + [(t['lat'], t['lon']) for t in goal.args.get('targets') or []]
        agent._map(sb, st, pts)
        h2 = Harness(st, sb, '', sb.id)
        pl2 = Planner(sb, h2, st)
        g2 = sb.goal(goal.name, copy.deepcopy(goal.args), dict(cons, only=ids))
        outcome, text = pl2.pursue(g2)
        if outcome != 'call' or not h2.proposals or _sig(h2.proposals) in sigs:
            continue
        sigs.add(_sig(h2.proposals))
        plans.append(dict(key=key, summary=label, sandbox=sb, proposals=list(h2.proposals), superseded=list(pl2.superseded), reply=text))
    if len(plans) < 2:
        return []
    n_default, out = len({p['robot_id'] for p in plans[0]['proposals']}), []
    for i, pl_ in enumerate(plans):
        oid, props = 'ABC'[i], pl_['proposals']
        rids = list(dict.fromkeys(p['robot_id'] for p in props))
        lv, why = risk(st, props, goal)
        conf, basis = confidence(source, pred, len(rids), n_default)
        sess.options[oid] = dict(pl_, source=source, pred=pred)
        out.append(dict(id=oid, label=f'Plan {oid}', summary=pl_['summary'], robot_ids=rids, est_time_s=est_time(st, props),
                        risk=lv, risk_why=why, confidence=conf, confidence_basis=basis, proposals=props))
    sess.options_pub = out
    return out
