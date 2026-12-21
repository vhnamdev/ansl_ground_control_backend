"""API v2: sessions, interpretation (stop rule -> team NLU -> parser -> ask back) and events. Every action goes through
the harness; PROPOSE tools only return proposals, STOP returns an immediate stop. Nothing here executes a robot command."""
import copy
import logging
import re
import unicodedata

from . import onboard, teamskills
from .team.llm_intents import detector_note, llm_intents
from .harness import Harness, State
from .harness.geo import centroid, resolve_target as geo_target, square
from .planner.constraints import parse_constraints
from .planner.nlu_goals import decisive, intents_from_pred
from .planner import options
from .planner.catalog import catalog
from .planner.gridmap import fit
from .planner.planner import ACTIVE_STATES, PERSON, Planner, render
from .planner.session import Store
from .planner.text import fmt_eta, hook_msg, tx
from .team import parser as tp
from .team.build import build
from .team.model import Ctx, Robot, resolve_robot
from .team.nlu_assemble import _flat
from .team.replies import reply as v1_reply
from .team.tools import valid_area
from .ugv_nlu.lang import detect

log = logging.getLogger('orgcs_coordinator')
NEAREST = re.compile(r'gan .*nhat|ai gan|nearest|closest|가장 가까|제일 가까')
ETA = re.compile(r'bao lau|\beta\b|how long|mat bao nhieu|얼마나 걸|몇 분')
DIRECT = ('scout_area', 'go_to', 'hold', 'return_home', 'takeoff', 'land', 'pause_mission', 'resume_mission',
          'orbit', 'spiral_search', 'patrol', 'deliver')
MAX_TEAM, MAX_TEXT = 64, 500
COORDS = re.compile(r'(-?\d{1,3}\.\d+)[\s,;]+(-?\d{1,3}\.\d+)')      # decimals only, so "2 robots" is not a point
DEFAULT_RADIUS_M, MAX_RADIUS_M = 200., 2000
KINDS = dict(call='task', answer='status', clarify='clarify', refuse='refuse', stop='stop')


class Reply(Exception):
    """Early exit with a final (outcome, reply)."""

    def __init__(self, outcome, text):
        super().__init__(text)
        self.outcome, self.text = outcome, text


def _team(req):
    team = req.get('team')
    if not isinstance(team, list) or len(team) > MAX_TEAM:
        raise ValueError('team must be a list')
    out, seen = [], set()
    for r in team:
        if not isinstance(r, dict) or not isinstance(r.get('robot_id'), str) or not isinstance(r.get('vehicle_type'), str):
            raise ValueError('team entries need robot_id and vehicle_type')
        if r['robot_id'] in seen:
            raise ValueError('duplicate robot_id')
        seen.add(r['robot_id'])
        out.append(dict(robot_id=r['robot_id'], vehicle_type=r['vehicle_type'].lower(), role=str(r.get('role', '')).lower()))
    return out


class Agent:
    def __init__(self, cfg, interp, store=None):
        self.cfg, self.interp, self.store = cfg, interp, store or Store()

    # ---------------------------------------------------------------- endpoints
    def create_session(self, req):
        if not isinstance(req, dict):
            raise ValueError('body must be an object')
        area = req.get('area') or []
        if area and not valid_area(area):
            raise ValueError('area must be [[lat, lon], ...] with at least 3 points')
        mode, radius = req.get('mode') or 'explore', req.get('explore_radius_m') or 0
        if mode not in ('explore', 'known'):
            raise ValueError('mode must be explore or known')
        if isinstance(radius, bool) or not isinstance(radius, (int, float)) or not 0 <= radius <= MAX_RADIUS_M:
            raise ValueError('explore_radius_m must be a number from 0 to %d' % MAX_RADIUS_M)
        return dict(session_id=self.store.create(_team(req), area, mode, radius or DEFAULT_RADIUS_M).id)

    def catalog(self, lang):
        return catalog(lang if lang in ('vi', 'en', 'ko') else 'en')

    def _setup(self, req, lang):
        if not isinstance(req, dict) or not isinstance(req.get('session_id'), str):
            raise ValueError('session_id is required')
        sess = self.store.get(req['session_id'])
        state = req.get('state') or {}
        if not isinstance(state, dict):
            raise ValueError('state must be an object')
        area = state.get('area') or []
        if area:
            if not valid_area(area):
                raise ValueError('state.area must be [[lat, lon], ...]')
            sess.area = area
        st = State(sess.team, state, sess.area, self.cfg, lang)
        self._map(sess, st)
        h = Harness(st, sess, self.cfg.log, sess.id)
        ctx = Ctx([Robot(r['robot_id'], r['vehicle_type'], r['role']) for r in sess.team], st.detections, st.area, lang)
        return sess, st, h, Planner(sess, h, st), ctx

    def _map(self, sess, st, extra=()):
        """Map agent input: a grid around area (drawn or auto) + team + targets, regrown when a target falls off it;
        every request, what the flying UAVs see."""
        pts = (list(sess.area) if valid_area(sess.area) else []) + [(d['lat'], d['lon']) for d in st.detections] + list(extra)
        if pts:
            if sess.map is None:
                pts += [(r['lat'], r['lon']) for r in st.robots.values() if r['lat'] is not None]
            sess.map = fit(sess.map, pts)
        if sess.map is not None:
            for r in st.robots.values():
                if r['vehicle_type'] == 'uav' and r['online'] and r['lat'] is not None and r['mission_state'] in ACTIVE_STATES:
                    sess.map.observe(r['lat'], r['lon'], self.cfg.map_sensor_m)

    def _response(self, sess, st, h, pl, outcome, text, source, goal=None, pred=None, opts=()):
        sess.seen |= {str(d['id']) for d in st.detections}
        g = goal or next((g for g in reversed(sess.goals) if g.status == 'active'), None)
        return dict(outcome=outcome, reply=text, lang=st.lang, source=source,
                    goal=dict(name=g.name, args=g.args, constraints=g.constraints) if g else dict(name=None, args={}, constraints={}),
                    plan=dict(tree=[render(n) for n in sess.roots]), proposals=h.proposals, trace=h.trace,
                    superseded=pl.superseded, team_map=sess.map.public() if sess.map is not None else None,
                    nlu=None if source == 'event' else self._nlu(source, st.lang, outcome, pred), steps=h.steps, options=list(opts))

    @staticmethod
    def _nlu(source, lang, outcome, pred):
        if source == 'nlu' and pred:
            return dict(source=source, lang=lang, kind=pred['kind'], confidence=pred['kind_p'],
                        acts=sorted((dict(name=a, score=s) for a, s in (pred.get('acts') or {}).items() if s >= .1), key=lambda a: -a['score']),
                        slots=[dict(text=s['text'], label=s['tag']) for s in pred.get('spans') or []])
        return dict(source=source, lang=lang, kind=KINDS.get(outcome, outcome), confidence=1.0, acts=[], slots=[])

    def event(self, req):
        ev = req.get('event') if isinstance(req, dict) else None
        if not isinstance(ev, dict) or not isinstance(ev.get('code'), str):
            raise ValueError('event.code is required')
        with self.store.lock:
            sess = self.store.get(req['session_id']) if isinstance(req.get('session_id'), str) else None
            lang = req.get('lang') if req.get('lang') in ('vi', 'en', 'ko') else getattr(sess, 'lang', 'en')
            sess, st, h, pl, _ = self._setup(req, lang)
            if ev['code'] == 'nav.request':          # a self-driving ground robot asks for its next task
                outcome, text = onboard.answer(sess, h, ev, lang, self.interp.llm)
            else:
                outcome, text = pl.on_event(ev)
            # The world moved on: earlier plan options are stale. The 3 s map.tick only counts when it changed the
            # plan, else the operator could never pick a card more than 3 s after the answer.
            if ev['code'] != 'map.tick' or h.proposals or pl.superseded:
                sess.options, sess.options_pub = {}, []
            return self._response(sess, st, h, pl, outcome, text, 'event')

    def interpret(self, req):
        if isinstance(req, dict) and req.get('select_option'):
            return self._select(req)
        text = req.get('text') if isinstance(req, dict) else None
        if not isinstance(text, str) or not text.strip() or len(text) > MAX_TEXT:
            raise ValueError('text is required (max %d chars)' % MAX_TEXT)
        text = unicodedata.normalize('NFC', text)
        lang = req.get('lang') if req.get('lang') in ('vi', 'en', 'ko') else detect(text)
        pred = {}
        with self.store.lock:
            sess, st, h, pl, ctx = self._setup(req, lang)
            sess.lang = lang
            sess.options, sess.options_pub = {}, []
            # Sandbox base for plan options B/C: the session as it was before the default plan ran (>= 2 online robots).
            snap = copy.deepcopy(sess) if sum(r['online'] for r in st.robots.values()) >= 2 else None
            def stop(source):
                pl.cancel_all()
                h.call('stop', {'robot_id': 'all'}, tx('r_stop', lang))
                return self._response(sess, st, h, pl, 'stop', tx('a_stopped', lang), source, pred=pred)
            if tp.is_stop(text):
                return stop('stop_rule')
            cons, clean = parse_constraints(text)
            clean = clean or text
            source = 'parser'
            try:
                try:
                    intents, source = self._intents(clean, ctx, pred)     # fast NLU/parser reading (~10 ms)
                except Reply as nlu_reply:             # NLU says chat / nothing pending: the LLM still reads it
                    if self.interp.llm is None or nlu_reply.outcome == 'stop':
                        raise
                    intents, source = None, 'nlu'
                llm_note = ''
                # 2026-12-14 owner: not everything via Qwen. A decisive NLU reading (see Config.nlu_first_min) answers alone.
                sure = (self.cfg.nlu_first and source == 'nlu' and bool(intents) and decisive(pred, self.cfg.nlu_first_min))
                if self.interp.llm is not None and not sure:
                    # The LLM understands every command (2026-12-07 owner: the AI must understand, no patched rules),
                    # with the NLU reading as a hint. Measured: sealed set 94 % vs NLU 98 %, unseen phrasings 100 %
                    # vs NLU 63 % (NLU 7 confident wrong executions, LLM 0). LLM unavailable -> the NLU answer stands.
                    got = llm_intents(self.interp.llm, clean, ctx, st, pred)
                    if got is not None:
                        h.step('skill', 'llm', got[1] or '-')
                        intents, source, llm_note = got[0], 'llm', got[1]
                        if not intents:
                            raise Reply('clarify', got[1] or v1_reply('clarify', lang))
                if intents is None:
                    raise Reply(*self._unclear(clean, ctx))
                goal, texts, after = None, [], []
                for it in intents:
                    n0 = len(h.proposals)
                    outcome, out, g = self._exec(it, clean, cons, sess, st, h, pl, ctx, after)
                    if outcome not in ('call', 'answer'):
                        raise Reply(outcome, out)
                    texts.append(out)
                    goal = g or goal
                    after = [p['id'] for p in h.proposals[n0:]] or after
                outcome = 'call' if h.proposals else 'answer'
                if llm_note:
                    texts.insert(0, llm_note)       # e.g. what part of the request this team cannot do
                warn = detector_note(intents, st, lang)
                if warn:
                    texts.append(warn)
                reply = ' '.join(texts)
                opts = options.build(self, snap, sess, st, goal, cons, h, pl, source, pred, reply) if len(intents) == 1 else []
                return self._response(sess, st, h, pl, outcome, reply, source, goal, pred, opts)
            except Reply as r:
                if r.outcome == 'stop':
                    return stop('nlu')
                for p in h.proposals:                  # a later part of the sentence failed: offer nothing half-done
                    sess.proposals[p['id']]['status'] = 'cancelled'
                    for n in sess.nodes.values():
                        if n.pid == p['id']:
                            n.status, n.replaced = 'cancelled', True
                del h.proposals[:]
                # keep who understood the sentence (NLU or parser) even when the plan then asks back
                return self._response(sess, st, h, pl, r.outcome, r.text, source, pred=pred)

    def _select(self, req):
        """Choose plan option `select_option` of the last interpret. A = no-op (same options back). B/C: the option's
        sandbox becomes the live session; the default plan's still-pending proposals are reported as superseded."""
        lang = req.get('lang') if req.get('lang') in ('vi', 'en', 'ko') else 'en'
        with self.store.lock:
            sess = self.store.get(req['session_id']) if isinstance(req.get('session_id'), str) else None
            if sess is None:
                raise ValueError('session_id is required')
            oid = str(req['select_option']).upper()
            opt = getattr(sess, 'options', {}).get(oid)
            if opt is None:
                raise ValueError('unknown or expired plan option')
            lang = req['lang'] if req.get('lang') in ('vi', 'en', 'ko') else sess.lang
            default = sess.options['A']
            if opt['sandbox'] is None:
                keep, superseded, pub = dict(sess.options), [], sess.options_pub
            else:
                a_pids = [p['id'] for p in default['proposals'] if sess.proposals.get(p['id'], {}).get('status') == 'proposed']
                sb, keep, pub = opt['sandbox'], {}, []
                sb.id, sb.last_used, sb.lang, sb.area, sb.options = sess.id, sess.last_used, sess.lang, sess.area, {}
                sess.__dict__.update(sb.__dict__)           # same object in the Store, now holding plan B/C
                superseded = a_pids + [x for x in opt['superseded'] if x not in a_pids]
            sess, st, h, pl, _ = self._setup(req, lang)
            sess.options = keep
            h.proposals[:] = opt['proposals']
            pl.superseded = superseded
            sess.options_pub = pub if keep else []
            return self._response(sess, st, h, pl, 'call', opt['reply'], opt['source'], None, opt['pred'], sess.options_pub)

    # ---------------------------------------------------------------- understanding
    def _intents(self, text, ctx, pred):
        flat = _flat(text)
        nlu = self.interp.team_nlu
        if nlu is not None and not (NEAREST.search(flat) or ETA.search(flat)):    # shortcut: NLU has no nearest/eta labels yet
            try:
                pred.update(nlu.predict(text))
                r = intents_from_pred(pred, ctx, getattr(nlu, 'thresholds', None))
            except Exception as exc:
                log.warning('team NLU failed: %r', exc)
                r = None
            if r is not None:
                if r[0] == 'stop':
                    return [tp.Intent('stop', 'stop')], 'nlu'
                if r[0] in ('chat', 'nothing'):
                    raise Reply('refuse', v1_reply('chat' if r[0] == 'chat' else 'nothing_pending', ctx.lang))
                return r[1], 'nlu'
        if NEAREST.search(flat):
            return [tp.Intent('nearest', 'question', text, text)], 'parser'
        if ETA.search(flat):
            return [tp.Intent('eta', 'question', text, text)], 'parser'
        it = tp.parse(text, ctx)
        return ([it], 'parser') if it else (None, 'parser')

    @staticmethod
    def _unclear(text, ctx):
        if tp.looks_like_command(text, ctx):
            return 'clarify', v1_reply('clarify', ctx.lang)
        return 'refuse', v1_reply('chat', ctx.lang)

    # ---------------------------------------------------------------- execution
    def _target(self, it, ctx, st, key):
        status, val = tp.resolve_target(it.target_text, ctx)
        if status == 'ambiguous':
            raise Reply('clarify', v1_reply('ambiguous_target', ctx.lang, options=', '.join(val)))
        if status == 'none':
            raise Reply('clarify', v1_reply('no_detection' if not ctx.detections else key, ctx.lang))
        return val

    def _exec(self, it, text, cons, sess, st, h, pl, ctx, after):
        """-> (outcome, reply, goal|None). outcome: call | answer | clarify | refuse."""
        n, lang = it.name, ctx.lang
        rstatus = resolve_robot(it.robot_text, ctx, {'go_to': 'approach', 'scout_area': 'scout'}.get(n))[0] if it.robot_text else 'none'
        if it.kind in ('yes', 'no'):
            return 'refuse', v1_reply('nothing_pending', lang), None
        if it.kind == 'stop':
            raise Reply('stop', '')
        if n == 'scout_area' and onboard.ground_team(st):
            # Understood "scout / explore this area" for a ground team: each robot explores on its own.
            only = resolve_robot(it.robot_text, ctx)[1] if rstatus == 'ok' else None
            h.step('skill', 'explore', 'ground team: each robot explores with onboard navigation')
            return onboard.assign(sess, st, h, lang, only)
        if n in ('triage', 'perimeter'):
            outcome, out = teamskills.run(n, st, h, lang)
            return outcome, out, None
        goal = None
        if n == 'rescue' and sess.mode == 'known':
            pts = [(float(a), float(b)) for a, b in COORDS.findall(text) if abs(float(a)) <= 90 and abs(float(b)) <= 180]
            if not pts and not any(str(d.get('label', '')).lower() in PERSON for d in st.detections):
                return 'clarify', tx('a_need_pin', lang), None
            self._map(sess, st, pts)
            goal = sess.goal('rescue', dict(known=True, area=[], targets=[
                dict(id=f'point:{a},{b}', lat=a, lon=b, label='person') for a, b in pts]), cons)
        elif n == 'rescue':
            args = dict(area=st.area)
            if not valid_area(st.area):                 # explore without a drawn area: a square around the team
                ps = [(r['lat'], r['lon']) for r in st.robots.values() if r['lat'] is not None]
                if not ps:
                    return 'clarify', v1_reply('need_area', lang), None
                half = sess.explore_radius_m
                args = dict(area=square(*centroid(ps), half), auto=True, half_m=half)
                self._map(sess, st, args['area'])
            if it.detection_id:
                args['detection_id'] = it.detection_id
            goal = sess.goal('rescue', args, cons)
        elif n == 'search':
            goal = sess.goal('search', dict(area=st.area), cons)
        elif n == 'regroup':
            t = geo_target(st, self._target(it, ctx, st, 'need_point'))
            goal = sess.goal('regroup', dict(point=[t['lat'], t['lon']]), cons)
        elif n == 'recall' or (n == 'return_home' and rstatus == 'all'):
            goal = sess.goal('recall', {}, cons)
        elif n == 'hold' and rstatus == 'all':
            goal = sess.goal('hold_all', {}, cons)
        elif n == 'go_to' and rstatus == 'none':
            goal = sess.goal('respond', dict(target=geo_target(st, self._target(it, ctx, st, 'need_target'))), cons)
        if goal:
            if goal.name == 'search' and not valid_area(st.area):
                return 'clarify', v1_reply('need_area', lang), None
            outcome, text_ = pl.pursue(goal)
            return outcome, text_, goal
        if n == 'status' or n == 'list_detections' or n in ('nearest', 'eta'):
            out = self._question(it, ctx, st, h, rstatus)
            h.step('skill', 'answer', out[1])
            return out
        return self._direct(it, ctx, st, h, after)

    def _question(self, it, ctx, st, h, rstatus):
        lang, n = ctx.lang, it.name
        if n == 'list_detections':
            ds = h.call('list_detections', {}).value['detections']
            return 'answer', (tx('a_dets', lang, ts=', '.join(f'{d["id"]} ({d.get("label", "?")} {d["lat"]:.5f},{d["lon"]:.5f})' for d in ds))
                              if ds else tx('a_nodets', lang)), None
        if n == 'status':
            ids = resolve_robot(it.robot_text, ctx)[1] if rstatus == 'ok' else []
            rows = [h.call('get_robot', {'robot_id': ids[0]}).value] if ids else h.call('get_team', {}).value['robots']
            return 'answer', tx('a_status', lang, lines='; '.join(
                tx('a_robot', lang, r=r['robot_id'], vt=r['vehicle_type'], role=r['role'] or '-',
                   on=tx('a_online' if r['online'] else 'a_offline', lang), b='?' if r['battery_pct'] is None else f"{r['battery_pct']:g}")
                for r in rows)), None
        tgt = self._target(it, ctx, st, 'need_target')
        if n == 'nearest':
            rk = h.call('nearest', {'target': tgt}).value['ranking']
            if not rk:
                return 'answer', tx('a_nobody', lang), None
            rest = ', '.join(f"{r['robot_id']} ({fmt_eta(r['eta_s'])})" for r in rk[1:]) or '-'
            return 'answer', tx('a_nearest', lang, t=tgt.split(':', 1)[1], r=rk[0]['robot_id'], eta=fmt_eta(rk[0]['eta_s']),
                                d=f"{rk[0]['distance_m']:.0f}", rest=rest), None
        if rstatus != 'ok':
            raise Reply('clarify', v1_reply('need_robot' if rstatus == 'none' else 'ambiguous_robot', lang,
                                            options=', '.join(resolve_robot(it.robot_text, ctx)[1])))
        c = h.call('estimate_eta', {'robot_id': resolve_robot(it.robot_text, ctx)[1][0], 'target': tgt})
        if not c.ok:
            return 'refuse', c.msg, None
        v = c.value
        return 'answer', tx('a_eta', lang, r=v['robot_id'], t=tgt.split(':', 1)[1], eta=fmt_eta(v['eta_s']), d=f"{v['distance_m']:.0f}", v=v['speed_mps']), None

    def _direct(self, it, ctx, st, h, after):
        """scout_area / go_to / hold / return_home through the v1 resolver and validators, then the harness hooks."""
        res = build(it, ctx)
        if res.outcome != 'call':
            return res.outcome, res.reply, None
        bad, labels = [], []
        for t in res.tasks:
            if t['tool'] not in DIRECT:
                return 'refuse', v1_reply('unknown_tool', ctx.lang, tool=t['tool']), None
            label = tx('l_' + t['tool'], ctx.lang, r=t['robot_id'], t=str(t['args'].get('target', '')).partition(':')[2])
            c = h.call(t['tool'], dict(t['args'], robot_id=t['robot_id']), tx('r_direct', ctx.lang, label=label), after)
            if not c.ok:
                bad.append(hook_msg(c.code, ctx.lang, t['robot_id']))
                continue
            sess = h.sess
            n = sess.node(label, 'task', None, status='proposed', tool=t['tool'], robot_id=t['robot_id'], pid=c.value['id'])
            labels.append(label)
        if not labels:
            return 'refuse', ' '.join(bad), None
        return 'call', tx('a_direct', ctx.lang, n=len(labels), extra=' '.join(bad)).strip(), None
