"""Interpreter pipeline: stop rule -> team parser (alone only when sure) -> team NLU -> UGV NLU model (optional) -> LLM fallback (optional) -> clarify.
Never guesses: anything not understood becomes a clarify."""
import logging
import threading
import unicodedata

from .team import parser as tp
from .team.build import Result, build
from .team.model import Ctx, Robot
from .team.nlu_assemble import assemble
from .team.replies import reply
from .team.skills import SKILLS
from .team.tools import TOOLS, Invalid
from .ugv_nlu.lang import detect

log = logging.getLogger('orgcs_coordinator')
LLM_SCHEMA = {'type': 'object', 'required': ['action'], 'properties': {
    'action': {'enum': ['tool', 'skill', 'clarify', 'chat']},
    'name': {'enum': [t for t in TOOLS if t != 'stop'] + list(SKILLS)},
    'robot': {'type': 'string'}, 'target': {'type': 'string'}}}
LLM_SYSTEM = ('You route commands for a robot team. Reply with JSON only. action=tool or skill with the name; '
              'robot = the id, role or vehicle type the user said (verbatim); target = the detection id or '
              '"lat,lon" the user said. Use clarify if unsure; chat for anything else. Never invent ids.\n'
              'Tools: scout_area(robot) go_to(robot,target) hold(robot) return_home(robot) status(robot) '
              'list_detections. Skills: rescue (scout the drawn area), regroup(target), recall (all return home).')


def make_ctx(req):
    """Validated request dict -> Ctx. Raises ValueError on a malformed request."""
    if not isinstance(req, dict) or not isinstance(req.get('text'), str) or not req['text'].strip():
        raise ValueError('text is required')
    team = []
    for r in req.get('team') or []:
        if not isinstance(r, dict) or not isinstance(r.get('robot_id'), str):
            raise ValueError('team entries need robot_id')
        team.append(Robot(r['robot_id'], str(r.get('vehicle_type', '')).lower(), str(r.get('role', '')).lower()))
    dets = req.get('detections') or []
    if not all(isinstance(d, dict) and 'id' in d and isinstance(d.get('lat'), (int, float))
               and isinstance(d.get('lon'), (int, float)) for d in dets):
        raise ValueError('detections need id, lat, lon')
    lang = req.get('lang', 'auto')
    return Ctx(team, dets, req.get('area') or [], lang if lang in ('vi', 'en', 'ko') else detect(req['text']))


class Interpreter:
    def __init__(self, cfg, nlu=None, llm=None, team_nlu=None):
        """nlu: object with .interpret(text, lang) -> (pred, (outcome, value)); team_nlu: object with .predict(text) ->
        pred dict (+ optional .thresholds); llm: callable(messages, schema) -> dict."""
        self.nlu, self.llm, self.team_nlu = nlu, llm, team_nlu
        if team_nlu is None and cfg.team_nlu_model:
            self.team_nlu = self._load_team_nlu(cfg.team_nlu_model)
        if nlu is None and cfg.nlu_model:
            self.nlu = self._load_nlu(cfg.nlu_model)
        if llm is None and cfg.llm_model:
            from .ugv_nlu.llm import structured_chat
            self.llm = lambda m, s, timeout=30: structured_chat(m, s, model=cfg.llm_model, host=cfg.ollama_url, keep_alive=-1, timeout=timeout)
            # Load the model onto the GPU now and keep it there: a cold first request outlasts the 30 s call timeout.
            threading.Thread(target=self._warm, daemon=True).start()

    def _warm(self):
        try:
            self.llm([{'role': 'user', 'content': 'ok'}], {'type': 'object', 'properties': {}})
        except Exception as exc:          # ollama not running yet: the fallback just stays unavailable
            log.warning('LLM warm-up failed: %r', exc)

    @staticmethod
    def _load_nlu(path):
        try:
            from .ugv_nlu.nlu import NluModel
            m = NluModel(path)
            m.interpret('stop')
            return m
        except Exception as exc:     # openvino/tokenizers missing or bad path: run without NLU
            log.warning('NLU model %s not loaded: %r', path, exc)
            return None

    @staticmethod
    def _load_team_nlu(path):
        try:
            from .team.nlu_model import TeamNlu
            m = TeamNlu(path)
            m.predict('stop')
            return m
        except Exception as exc:     # openvino/tokenizers missing or bad path: run without the team NLU
            log.warning('team NLU model %s not loaded: %r', path, exc)
            return None

    def interpret(self, req):
        ctx = make_ctx(req)
        res, source = self._run(req['text'], ctx, bool(req.get('pending')))
        return dict(outcome=res.outcome, reply=res.reply, lang=ctx.lang, source=source, skill=res.skill, tasks=res.tasks)

    def _run(self, text, ctx, pending):
        lang = ctx.lang
        if tp.is_stop(text):
            return Result('stop', reply('stop', lang), [dict(id='a', tool='stop', robot_id='all', args={}, after=[])]), 'stop_rule'
        intent = tp.parse(text, ctx)
        if intent is not None and (self.team_nlu is None or tp.sure(text, intent)):
            res = build(intent, ctx)
            if intent.kind in ('yes', 'no') and not pending:
                res = Result('refuse', reply('nothing_pending', lang))
            return res, 'parser'
        res = self._team_nlu(text, ctx, pending)
        if res:
            return res, 'nlu'
        res = self._nlu(text, ctx, pending)
        if res:
            return res, 'nlu'
        res = self._llm(text, ctx)
        if res:
            return res, 'llm'
        if self.llm is not None or tp.looks_like_command(text, ctx):      # command-like but unclear -> ask back
            return Result('clarify', reply('clarify', lang)), 'parser'
        return Result('refuse', reply('chat', lang)), 'parser'                  # plain chat (UGV NLU convention)

    def _team_nlu(self, text, ctx, pending):
        """Retrained team model (training/team): kinds, acts and slots; the same build() and validators as the rules.
        Low confidence gives None (LLM, then clarify); a stop is executed from STOP_MIN up."""
        if self.team_nlu is None:
            return None
        try:
            pred = self.team_nlu.predict(unicodedata.normalize('NFC', text))
            return assemble(pred, ctx, pending, getattr(self.team_nlu, 'thresholds', None))
        except Exception as exc:
            log.warning('team NLU failed: %r', exc)
            return None

    def _nlu(self, text, ctx, pending):
        """The UGV model only knows single-vehicle commands: here it contributes the kinds stop / yes / no / status /
        refuse. Team intents (tools, skills, roles, areas) need the retrained model (see training/README.md)."""
        if self.nlu is None:
            return None
        try:
            _, (outcome, value) = self.nlu.interpret(text, ctx.lang)
        except Exception as exc:
            log.warning('NLU failed: %r', exc)
            return None
        lang = ctx.lang
        if outcome == 'call' and value.get('tool') == 'stop':
            return Result('stop', reply('stop', lang), [dict(id='a', tool='stop', robot_id='all', args={}, after=[])])
        if outcome == 'call' and value.get('tool') == 'status':
            return build(tp.Intent('status', 'tool'), ctx)
        if outcome in ('yes', 'no'):
            return Result(outcome, reply(outcome, lang)) if pending else Result('refuse', reply('nothing_pending', lang))
        if outcome == 'refuse':
            return Result('refuse', reply('chat', lang))
        return None

    def _llm(self, text, ctx):
        if self.llm is None:
            return None
        ctxt = 'Team: %s\nDetections: %s' % ([(r.robot_id, r.vehicle_type, r.role) for r in ctx.team],
                                             [(d['id'], d.get('label')) for d in ctx.detections])
        try:
            out = self.llm([{'role': 'system', 'content': LLM_SYSTEM + '\n' + ctxt},
                            {'role': 'user', 'content': text}], LLM_SCHEMA)
        except Exception as exc:
            log.warning('LLM failed: %r', exc)
            return None
        if not isinstance(out, dict):
            return None
        action, name = out.get('action'), out.get('name')
        if action == 'chat':        # LLM says chat
            return Result('refuse', reply('chat', ctx.lang))
        if action not in ('tool', 'skill') or name not in LLM_SCHEMA['properties']['name']['enum']:
            return None                                     # clarify / garbage -> generic clarify
        robot, target = str(out.get('robot') or ''), str(out.get('target') or '')
        # Same builder and validators as the rules; the LLM only names things, it cannot supply areas or ids.
        return build(tp.Intent(name, action, robot, target), ctx)
