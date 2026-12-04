"""HTN planner. Goals decompose by methods (Python functions with preconditions) into primitive tool calls that go
through the harness only; allocation is cost based (ETA = distance / cruise speed) with Hungarian for several
targets. Re-planning is event driven (see on_event / review). Nothing here sends a command: tools only propose."""
import math

from ..harness import REGISTRY, why_not
from ..harness.geo import centroid, eta, haversine, split_strips, square
from .gridmap import fit, parse_polygon
from .hungarian import hungarian
from .session import LIVE
from .text import T, fmt_eta, tx

GROUND = ('ugv', 'quadruped')
PERSON = ('person', 'victim', 'human', 'people', 'casualty', '')
KNOWN_HALF_M = 30                                   # known mode: scout a 60 m square around the target
MAX_HALF_M = 1000                                   # explore mode: widest auto square
SHADOW_M = 60                                       # explore: ground team re-advances when the UAV has moved this far
PREFER_PEN = 1e6
FAR = 1e5                                          # ETA used when a robot has no position
COMPLETE = ('mission.completed', 'mission.complete', 'mission.succeeded')
FAILED = ('mission.failed', 'mission.aborted')
ACTIVE_STATES = ('active', 'running', 'executing', 'in_progress')


def matches(items, r):
    return r['robot_id'].lower() in items or r['role'] in items or r['vehicle_type'] in items


def derive(n):
    kids = [c for c in n.children if not c.replaced]
    if not kids:
        return n.status
    s = [derive(c) for c in kids]
    if all(x == 'done' for x in s):
        return 'done'
    for k in ('failed', 'blocked', 'active', 'proposed', 'waiting'):
        if k in s:
            return k
    return 'pending'


def render(n):
    return dict(id=n.id, label=n.label, children=[render(c) for c in n.children], status=derive(n))


def target_arg(t):
    return t['id'] if t['id'].startswith('point:') else f"detection:{t['id']}"


class Planner:
    def __init__(self, sess, h, st):
        self.sess, self.h, self.st, self.lang = sess, h, st, st.lang
        self.superseded, self.notes, self.suffix = [], [], ''

    def t(self, key, **kw):
        return tx(key, self.lang, **kw)

    def skill(self, name, detail=''):
        self.h.step('skill', name, detail)

    # ---------------------------------------------------------------- helpers
    def _why(self, code, r):
        k = 'w_' + code
        return self.t(k, m=f'{self.st.cfg.min_battery_pct:g}') if k in T else code

    def pool(self, tool, c, exclude=()):
        """Robots allowed to take `tool` (same pre-hooks as the harness) and by the goal's constraints."""
        tl = REGISTRY[tool]
        out = []
        for rid, r in self.st.robots.items():
            if rid in exclude or why_not(self.st, tl, rid):
                continue
            if matches(set(c.get('exclude') or ()), r) or (c.get('only') and not matches(set(c['only']), r)):
                continue
            out.append(r)
        return out

    def cost(self, r, c, s):
        return s + (PREFER_PEN if c.get('prefer') and not matches(set(c['prefer']), r) else 0.)

    def eta(self, r, lat, lon):
        e = eta(self.st, r, lat, lon)
        return e if e else (None, FAR)

    def busy(self, tools):
        """Robots with live work in `tools`. Advancing behind the scout does not count: that robot is free to take a task."""
        return {n.robot_id for n in self.sess.tasks() if n.status in LIVE and not n.replaced and n.tool in tools
                and (n.redo or {}).get('method') != 'advance'}

    def _issue(self, parent, tool, r, args, reason, label, after=(), redo=None, exclude=(), goal=None):
        c = self.h.call(tool, dict(args, robot_id=r['robot_id']), reason + self.suffix, after)
        if not c.ok:
            n = self.sess.node(self.t('n_blocked', what=label), 'task', parent, status='blocked')
        else:
            n = self.sess.node(label, 'task', parent, status='proposed', tool=tool, robot_id=r['robot_id'],
                               pid=c.value['id'], redo=redo, exclude=set(exclude))
        n.goal = goal
        return n

    def route(self, r, lat, lon):
        """-> (waypoints after the robot, length_m, via_map). A* on the map agent's grid, else a straight line."""
        m = self.sess.map
        if m is not None and r.get('lat') is not None:
            res = m.astar((r['lat'], r['lon']), (lat, lon))
            if res:
                return res[0], res[1], True
        return [[lat, lon]], self.eta(r, lat, lon)[0], False

    def _go(self, parent, r, lat, lon, target, reason, label, after=(), redo=None, exclude=(), goal=None, route=None):
        """go_to with the A* route in its args (ground robots), so the web drives the route, not a straight line."""
        args = {'target': target}
        if r['vehicle_type'] in GROUND:
            path, pm, ok = route or self.route(r, lat, lon)
            d = self.eta(r, lat, lon)[0]
            args.update(path=path, path_m=round(pm or 0, 1))
            reason += self.t('r_path', pm=_d(pm), k=len(path), d=_d(d)) if ok else self.t('r_nopath')
        n = self._issue(parent, 'go_to', r, args, reason, label, after, redo, exclude, goal)
        if n.pid:
            n.dest, n.path = (lat, lon, target), args.get('path')
        return n

    def _blocked(self, parent, what, goal):
        n = self.sess.node(self.t('n_blocked', what=what), 'task', parent, status='blocked')
        n.goal = goal
        return n

    def _retire(self, n, status):
        n.status, n.replaced = status, True
        p = self.sess.proposals.get(n.pid)
        if p and p['status'] == 'proposed':
            p['status'] = status
            self.superseded.append(n.pid)

    def _preempt(self, r, tools=None):
        for n in self.sess.tasks():
            if n.robot_id == r['robot_id'] and n.status in LIVE and not n.replaced and (tools is None or n.tool in tools):
                self._retire(n, 'superseded')

    def cancel_all(self):
        for g in self.sess.goals:
            if g.status == 'active':
                g.status = 'cancelled'
        for n in self.sess.nodes.values():
            if n.kind != 'task' and n.status in ('waiting', 'pending', 'proposed'):
                n.status = 'cancelled'
            elif n.kind == 'task' and not n.replaced and n.status in LIVE:
                self._retire(n, 'cancelled')

    def _end_goal(self, g):
        g.status = 'superseded'
        stack = [g.node] if g.node else []
        while stack:
            n = stack.pop()
            stack += n.children
            if n.kind == 'task' and not n.replaced and n.status in LIVE:
                self._retire(n, 'superseded')
            elif n.kind != 'task':
                n.status = 'cancelled'

    # ---------------------------------------------------------------- methods
    def search(self, goal, parent, exclude=()):
        """search(area): a capable UAV scouts it; else ground robots survey equal strips (assigned by Hungarian)."""
        area, c = goal.args['area'], goal.constraints
        self.skill('search', self.t('n_search'))
        cla, clo = centroid(area)
        uavs = self.pool('scout_area', c, exclude)
        if uavs:
            def key(r):
                return self.cost(r, c, self.eta(r, cla, clo)[1])
            r = min(uavs, key=key)
            d, s = self.eta(r, cla, clo)
            reason = self.t('r_scout', r=r['robot_id'], b=_b(r), m=f'{self.st.cfg.min_battery_pct:g}', eta=_e(d, s), d=_d(d))
            return [self._issue(parent, 'scout_area', r, {'area': area}, reason,
                                self.t('l_scout_area', r=r['robot_id']), redo=dict(method='search'), exclude=exclude, goal=goal)]
        skipped = []
        for r in self.st.robots.values():
            if r['vehicle_type'] == 'uav':
                w = why_not(self.st, REGISTRY['scout_area'], r['robot_id'])
                skipped.append(f"{r['robot_id']} ({self._why(w or 'excluded', r)})")
        why = self.t('w_no_uav', skipped=', '.join(skipped) or self.t('w_none'))
        free = self.busy(('go_to', 'survey_area', 'scout_area'))
        ground = [r for r in self.pool('survey_area', c, exclude) if r['robot_id'] not in free]
        strips = split_strips(area, len(ground)) if ground else []
        if not strips:
            self.notes.append(why)
            return [self._blocked(parent, self.t('n_search'), goal)]
        cost = [[self.cost(r, c, self.eta(r, *centroid(s))[1]) for s in strips] for r in ground]
        out = []
        for i, j in sorted(hungarian(cost), key=lambda p: p[1]):
            r, s = ground[i], strips[j]
            d, sec = self.eta(r, *centroid(s))
            reason = self.t('r_survey', r=r['robot_id'], vt=r['vehicle_type'], b=_b(r), i=j + 1, n=len(strips), why=why, eta=_e(d, sec))
            self._preempt(r, ('go_to',))
            out.append(self._issue(parent, 'survey_area', r, {'area': s}, reason,
                                   self.t('l_survey_area', r=r['robot_id'], i=j + 1, n=len(strips)),
                                   redo=dict(method='strip', area=s, i=j + 1, n=len(strips)), exclude=exclude, goal=goal))
        return out

    def _strip(self, goal, parent, redo, exclude):
        c, s = goal.constraints, redo['area']
        free = self.busy(('go_to', 'survey_area', 'scout_area'))
        pool = [r for r in self.pool('survey_area', c, exclude) if r['robot_id'] not in free]
        if not pool:
            return [self._blocked(parent, self.t('l_survey_area', r='-', i=redo['i'], n=redo['n']), goal)]
        r = min(pool, key=lambda r: self.cost(r, c, self.eta(r, *centroid(s))[1]))
        d, sec = self.eta(r, *centroid(s))
        reason = self.t('r_survey', r=r['robot_id'], vt=r['vehicle_type'], b=_b(r), i=redo['i'], n=redo['n'],
                        why=self.t('w_failed') if exclude else '', eta=_e(d, sec))
        self._preempt(r, ('go_to',))
        return [self._issue(parent, 'survey_area', r, {'area': s}, reason, self.t('l_survey_area', r=r['robot_id'], i=redo['i'], n=redo['n']),
                            redo=redo, exclude=exclude, goal=goal)]

    def _live_child(self, node, role):
        return next((c for c in node.children if c.redo and c.redo.get('role') == role and not c.replaced
                     and c.status in LIVE + ('done',)), None)

    def _role_pool(self, c, role, exclude, used):
        busy = self.busy(('go_to',))
        pool = [r for r in self.pool('go_to', c, exclude)
                if r['vehicle_type'] in GROUND and r['robot_id'] not in used and r['robot_id'] not in busy]
        if role == 'supply':
            return [r for r in pool if r['role'] == 'supply']
        return [r for r in pool if r['role'] == 'approach'] or [r for r in pool if r['role'] != 'supply']

    def respond(self, goal, targets, parent, exclude=(), roles=('approach', 'supply'), nodes=None):
        """respond(target): approach robot (ground, lowest ETA, Hungarian over several targets) then supply robot after it."""
        c, nodes = goal.constraints, nodes if nodes is not None else {}
        self.skill('respond', self.t('g_respond', t=', '.join(t['id'] for t in targets)))
        for t in targets:
            if t['id'] not in nodes:
                nodes[t['id']] = self.sess.node(self.t('g_respond', t=t['id']), 'method', parent)
                nodes[t['id']].goal = goal
            self.sess.targets[t['id']] = nodes[t['id']]
        used, out = set(), []
        for role in roles:
            pool = self._role_pool(c, role, exclude, used)
            tg = [t for t in targets if role == 'approach' or self._live_child(nodes[t['id']], 'approach')]
            pairs = hungarian([[self.cost(r, c, self.eta(r, t['lat'], t['lon'])[1]) for t in tg] for r in pool]) if pool and tg else []
            done = set()
            for i, j in sorted(pairs, key=lambda p: p[1]):
                r, t = pool[i], tg[j]
                d, s = self.eta(r, t['lat'], t['lon'])
                used.add(r['robot_id'])
                after = [self._live_child(nodes[t['id']], 'approach').pid] if role == 'supply' else []
                reason = self.t('r_' + role, r=r['robot_id'], vt=r['vehicle_type'], b=_b(r), t=t['id'], eta=_e(d, s), d=_d(d), n=len(pool))
                self._preempt(r)
                out.append(self._go(nodes[t['id']], r, t['lat'], t['lon'], target_arg(t), reason,
                                    self.t('l_' + role, r=r['robot_id'], t=t['id']), after,
                                    redo=dict(method='respond', role=role, target=t), exclude=exclude, goal=goal))
                done.add(t['id'])
            missing = [t['id'] for t in tg if t['id'] not in done]
            if missing and role == 'approach':
                for tid in missing:
                    out.append(self._blocked(nodes[tid], self.t('l_approach', r='-', t=tid), goal))
                self.notes.append(self.t('a_unassigned', ts=', '.join(missing)))
            elif missing:
                self.notes.append(self.t('a_unassigned', ts=', '.join(f'{m} (supply)' for m in missing)))
        return out

    def advance(self, goal, parent, point=None):
        """While the UAV searches, the lead ground robot (a UGV first) drives into the area on an A* route and the
        other ground robots follow its track: their route goes to the lead, then along the lead's route."""
        pool = [r for r in self.pool('go_to', goal.constraints) if r['vehicle_type'] in GROUND and r['lat'] is not None]
        if not pool:
            return []
        self.skill('advance', self.t('n_advance'))
        la, lo = point or centroid(goal.args['area'])
        lead = min(pool, key=lambda r: (r['vehicle_type'] != 'ugv', self.eta(r, la, lo)[1]))
        tgt = f'point:{la:.7f},{lo:.7f}'
        route = self.route(lead, la, lo)
        first = self._go(parent, lead, la, lo, tgt, self.t('r_advance', r=lead['robot_id'], b=_b(lead)),
                         self.t('l_advance', r=lead['robot_id']), redo=dict(method='advance'), goal=goal, route=route)
        out = [first]
        for f in pool:
            if f is lead:
                continue
            self.skill('follow', self.t('l_follow', r=f['robot_id'], lead=lead['robot_id']))
            head, hm, ok = self.route(f, lead['lat'], lead['lon'])
            out.append(self._go(parent, f, la, lo, tgt, self.t('r_follow', r=f['robot_id'], lead=lead['robot_id'], b=_b(f)),
                                self.t('l_follow', r=f['robot_id'], lead=lead['robot_id']), [first.pid] if first.pid else [],
                                redo=dict(method='advance'), goal=goal,
                                route=(head + route[0], (hm or 0) + (route[1] or 0), ok or route[2])))
        return out

    def shadow(self):
        """Explore with the auto square: the ground team (UGV leads, quadruped follows) trails the scout UAV, so it
        is close by when someone is found. Re-planned each time the UAV has moved SHADOW_M; stops once a person
        target is being handled."""
        g = next((g for g in reversed(self.sess.goals) if g.status == 'active' and g.name == 'rescue'), None)
        if g is None or not g.args.get('auto') or any(self.handled(t) for t in self.sess.targets):
            return 0
        uav = next((r for r in self.st.robots.values() if r['vehicle_type'] == 'uav' and r['lat'] is not None
                    and r['mission_state'] in ACTIVE_STATES), None)
        last = getattr(self.sess, 'shadow_at', None)
        if uav is None or (last and haversine(last[0], last[1], uav['lat'], uav['lon']) < SHADOW_M):
            return 0
        self.sess.shadow_at = (uav['lat'], uav['lon'])
        for n in self.sess.tasks():                      # the previous trailing legs are replaced
            if not n.replaced and n.status in LIVE and (n.redo or {}).get('method') == 'advance':
                self._retire(n, 'superseded')
        parent = getattr(self.sess, 'shadow_node', None)
        if parent is None:
            parent = self.sess.shadow_node = self.sess.node(self.t('n_advance'), 'method', g.node)
        return len(self.advance(g, parent, (uav['lat'], uav['lon'])))

    def reroute(self):
        """A new obstacle blocks a live route: withdraw it and propose the same trip on a fresh A* route."""
        m, count = self.sess.map, 0
        self.skill('reroute', self.t('d_reroute'))
        for n in [x for x in self.sess.tasks() if not x.replaced and x.status in LIVE and x.tool == 'go_to' and x.path and x.dest]:
            r = self.st.robots.get(n.robot_id)
            if m is None or not r or r['lat'] is None or not m.blocked_path([[r['lat'], r['lon']]] + n.path):
                continue
            self._retire(n, 'superseded')
            lat, lon, tgt = n.dest
            self._go(n.parent, r, lat, lon, tgt, self.t('r_reroute', r=r['robot_id'], l=n.label), n.label,
                     redo=n.redo, exclude=n.exclude, goal=n.goal)
            count += 1
        return count

    def _each(self, goal, tool, key, parent, point=None):
        """regroup / recall / hold_all: one proposal per eligible robot."""
        c, out, skipped = goal.constraints, [], []
        eligible = {r['robot_id'] for r in self.pool(tool, c)}
        for rid, r in self.st.robots.items():
            if tool == 'go_to' and r['vehicle_type'] not in GROUND:
                continue
            if rid not in eligible:
                if not matches(set(c.get('exclude') or ()), r):
                    skipped.append(f"{rid} ({self._why(why_not(self.st, REGISTRY[tool], rid) or 'excluded', r)})")
                continue
            self._preempt(r)
            args, kw = {}, dict(r=rid)
            if point:
                d, s = self.eta(r, *point)
                args, kw = {'target': f'point:{point[0]},{point[1]}'}, dict(r=rid, eta=_e(d, s), d=_d(d), b=_b(r))
            label = self.t('l_' + tool, r=rid, t='%s,%s' % tuple(point) if point else '')
            if tool == 'go_to':
                out.append(self._go(parent, r, point[0], point[1], args['target'], self.t(key, **kw), label, goal=goal))
            else:
                out.append(self._issue(parent, tool, r, args, self.t(key, **kw), label, goal=goal))
        if skipped:
            self.notes.append(self.t('a_unassigned', ts=', '.join(skipped)))
        return out

    # ---------------------------------------------------------------- goals
    def targets_for(self, goal, only_new=True):
        out = []
        for d in self.st.detections:
            if str(d.get('label', '')).lower() in PERSON and not (only_new and self.handled(str(d['id']))):
                out.append(dict(id=str(d['id']), lat=d['lat'], lon=d['lon'], label=d.get('label', '')))
        return out

    def handled(self, tid):
        n = self.sess.targets.get(tid)
        return n is not None and derive(n) not in ('blocked', 'failed', 'cancelled', 'superseded')

    def pursue(self, goal):
        """-> (outcome, reply). Proposals accumulate in the harness."""
        for g in self.sess.goals:
            if g is not goal and g.status == 'active' and g.name == goal.name and goal.name in ('rescue', 'search'):
                self._end_goal(g)
        if goal.name in ('recall', 'hold_all'):
            self.cancel_all()
            goal.status = 'active'
        self.notes = []
        if goal.name == 'rescue':
            root = goal.node = self.sess.node(self.t('g_rescue'), 'goal')
            self.skill('rescue', self.t('g_rescue'))
            ids = [goal.args['detection_id']] if goal.args.get('detection_id') else None
            tg = [t for t in self.targets_for(goal) if ids is None or t['id'] in ids]
            if goal.args.get('known'):                             # target known: confirm it from the air, send robots now
                tg += goal.args['targets']
                if tg:
                    self.skill('locate', self.t('d_locate', t=tg[0]['id']))
                    goal.args['area'] = square(tg[0]['lat'], tg[0]['lon'], KNOWN_HALF_M)
                    if self.pool('scout_area', goal.constraints):
                        self.search(goal, self.sess.node(self.t('n_search'), 'method', root))
                    self.respond(goal, tg, root)
                return self._done('a_respond', goal, t=', '.join(t['id'] for t in tg))
            auto = goal.args.get('auto')
            if auto:
                self.skill('explore', self.t('d_explore', n=goal.args['half_m']))
            found = self.search(goal, self.sess.node(self.t('n_search'), 'method', root))
            if any(n.tool == 'scout_area' for n in found) and not auto:   # the UAV maps ahead; ground robots move up meanwhile
                self.advance(goal, self.sess.node(self.t('n_advance'), 'method', root))
            self.sess.node(self.t('n_wait'), 'wait', root, status='waiting')
            if tg:
                self.respond(goal, tg, root)
            return self._done('a_rescue', goal)
        if goal.name == 'search':
            root = goal.node = self.sess.node(self.t('g_search'), 'goal')
            self.search(goal, root)
            return self._done('a_search', goal)
        if goal.name == 'respond':
            t = goal.args['target']
            root = goal.node = self.sess.node(self.t('g_respond', t=t['id']), 'goal')
            self.respond(goal, [t], root)
            return self._done('a_respond', goal, t=t['id'])
        self.skill(goal.name, self.t('g_' + goal.name, t=''))
        if goal.name == 'regroup':
            p = tuple(goal.args['point'])
            root = goal.node = self.sess.node(self.t('g_regroup', t='%s,%s' % tuple(p)), 'goal')
            self._each(goal, 'go_to', 'r_regroup', root, point=p)
            return self._done('a_regroup', goal)
        if goal.name == 'recall':
            root = goal.node = self.sess.node(self.t('g_recall'), 'goal')
            self._each(goal, 'return_home', 'r_recall', root)
            return self._done('a_recall', goal)
        root = goal.node = self.sess.node(self.t('g_hold_all'), 'goal')
        self._each(goal, 'hold', 'r_hold', root)
        return self._done('a_hold_all', goal)

    def _done(self, key, goal, **kw):
        n = len(self.h.proposals)
        extra = ' '.join(self.notes)
        goal.node.goal = goal
        if n == 0:
            return 'refuse', self.t('a_none', why=extra or self.t('w_none'))
        return 'call', self.t(key, n=n, extra=extra, **kw).strip()

    # ---------------------------------------------------------------- events
    def _find(self, rid, attrs):
        pid = attrs.get('proposal_id')
        for n in self.sess.tasks():
            if not n.replaced and n.status in LIVE and ((pid and n.pid == pid) or (not pid and n.robot_id == rid)):
                return n

    def reassign(self, n, failed=False, why=''):
        parent, goal = n.parent, n.goal
        excl = set(n.exclude) | {n.robot_id}
        self._retire(n, 'failed' if failed else 'superseded')
        self.suffix = self.t('r_replace', old=n.robot_id, why=why)
        try:
            if n.redo is None:
                return []
            m = n.redo['method']
            if m == 'advance':
                return []
            if m == 'search':
                return self.search(goal, parent, excl)
            if m == 'strip':
                return self._strip(goal, parent, n.redo, excl)
            role, t = n.redo['role'], n.redo['target']
            new = self.respond(goal, [t], parent.parent, excl, (role,), {t['id']: parent})
            if role == 'approach':                       # the supply robot waits for the approach proposal: relink it
                for sib in [c for c in parent.children if c.redo and c.redo.get('role') == 'supply' and not c.replaced and c.status in LIVE]:
                    self._retire(sib, 'superseded')
                    new += self.respond(goal, [t], parent.parent, sib.exclude, ('supply',), {t['id']: parent})
            return new
        finally:
            self.suffix = ''

    def review(self):
        """Proposals whose robot no longer fits (offline, battery below min, capability) are superseded and re-planned."""
        count = 0
        for n in [x for x in self.sess.tasks() if not x.replaced and x.status in LIVE]:
            r = self.st.robots.get(n.robot_id)
            if r and n.status == 'proposed' and r['mission_state'] in ACTIVE_STATES:
                n.status = 'active'
            code = why_not(self.st, REGISTRY[n.tool], n.robot_id) if r else 'unknown_robot'
            if code in ('offline', 'battery', 'unknown_robot', 'no_capability'):
                self.reassign(n, why=self._why(code, r))
                count += 1
        return count

    def on_event(self, ev):
        """-> (outcome, reply). New proposals / superseded ids are collected on the harness and self."""
        code, rid, attrs = ev.get('code', ''), ev.get('robot_id', ''), ev.get('attributes') or {}
        self.notes, msg = [], ''
        if code == 'detection.found':
            msg = self._detection(attrs)
        elif code == 'obstacle.found':
            poly, oid = parse_polygon(attrs.get('polygon')), str(attrs.get('obstacle_id') or '')
            if self.sess.map is not None and poly and oid and self.sess.map.add_obstacle(oid, poly):
                self.skill('map', self.t('e_obstacle', o=oid))
                k = self.reroute()
                msg = self.t('e_obstacle', o=oid) + (' ' + self.t('e_reroute', n=k) if k else '')
        elif code in COMPLETE:
            n = self._find(rid, attrs)
            if n:
                n.status = 'done'
                self.sess.proposals[n.pid]['status'] = 'done'
                msg = self.t('e_done', r=rid)
                msg = (msg + ' ' + self._widen(n)).strip()
        elif code in FAILED:
            n = self._find(rid, attrs)
            if n:
                self.reassign(n, failed=True, why=self.t('w_failed'))
                msg = self.t('e_failed', r=rid)
        if code == 'map.tick' and self.shadow():
            msg = self.t('n_advance')
        moved = self.review()
        if moved:
            msg = (msg + ' ' + self.t('e_reassign', n=moved, extra='')).strip()
        if not self.h.proposals and not self.superseded and not msg and code != 'map.tick':
            msg = self.t('e_nothing', code=code)
        extra = ' '.join(self.notes)
        return ('call' if self.h.proposals else 'info'), (msg + ' ' + extra).strip()

    def _widen(self, n):
        """The auto-square scout finished and no person is being handled: scout a square twice as wide (capped)."""
        g = n.goal
        if not (n.tool == 'scout_area' and g and g.name == 'rescue' and g.status == 'active' and g.args.get('auto')) \
                or any(self.handled(t) for t in self.sess.targets) or g.args['half_m'] >= MAX_HALF_M \
                or not self.pool('scout_area', g.constraints):
            return ''
        half = min(g.args['half_m'] * 2, MAX_HALF_M)
        g.args.update(area=square(*centroid(g.args['area']), half), half_m=half)
        self.sess.map = fit(self.sess.map, g.args['area'])      # the grid must cover the new square
        self.skill('explore', self.t('r_widen', n=half).strip())
        self.suffix = self.t('r_widen', n=half)
        try:
            self.search(g, n.parent)
        finally:
            self.suffix = ''
        return self.t('e_widen', n=half)

    def _detection(self, attrs):
        ids = [str(attrs[k]) for k in ('detection_id', 'id') if attrs.get(k) is not None][:1]
        ids += [str(d['id']) for d in self.st.detections if str(d['id']) not in self.sess.seen and str(d['id']) not in ids]
        dets = {str(d['id']): d for d in self.st.detections}
        if ids and ids[0] not in dets and isinstance(attrs.get('lat'), (int, float)) and isinstance(attrs.get('lon'), (int, float)):
            dets[ids[0]] = dict(id=ids[0], lat=attrs['lat'], lon=attrs['lon'], label=attrs.get('label', ''))
        goal = next((g for g in reversed(self.sess.goals) if g.status == 'active' and g.name == 'rescue'), None)
        new = [dets[i] for i in ids if i in dets]
        self.sess.seen |= set(ids)
        if not new:
            return ''
        label = ', '.join(str(d['id']) for d in new)
        if goal is None:
            return self.t('e_noted', t=label)
        tg = [dict(id=str(d['id']), lat=d['lat'], lon=d['lon'], label=d.get('label', '')) for d in new
              if str(d.get('label', '')).lower() in PERSON and not self.handled(str(d['id']))]
        if not tg:
            return self.t('e_seen', t=label)
        self.respond(goal, tg, goal.node)
        return self.t('e_new', t=', '.join(t['id'] for t in tg), n=len(self.h.proposals), extra='').strip()


def _b(r):
    return '?' if r['battery_pct'] is None else f"{r['battery_pct']:g}"


def _e(d, s):
    return '?' if d is None else fmt_eta(s)


def _d(d):
    return '?' if d is None else f'{d:.0f}'
