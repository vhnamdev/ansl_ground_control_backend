"""Harness: validates args, runs pre-hooks, dispatches by permission, records the trace and a JSONL log.
READ runs and returns data. PROPOSE only returns a proposal (nothing is ever sent to a robot from here).
STOP returns a stop proposal at once (the web sends it automatically)."""
import json
import threading
import time
from dataclasses import dataclass

from .registry import PROPOSE, READ, STOP, ToolError, validate
from .tools import REGISTRY

_log_lock = threading.Lock()


def log_jsonl(path, obj):
    if path:
        with _log_lock, open(path, 'a', encoding='utf-8') as f:
            f.write(json.dumps(obj, ensure_ascii=False) + '\n')


# Backend capability vocabulary (lowercase URP command kinds + 'mission_items') each PROPOSE tool needs.
NEEDS = {'scout_area': {'mission_items', 'mission_start'}, 'survey_area': {'mission_items', 'mission_start'},
         'go_to': {'mission_items', 'mission_start'}, 'hold': {'hold'}, 'return_home': {'return_home'}, 'check_gap': {'nav_task'},
         'takeoff': {'takeoff'}, 'land': {'land'}, 'pause_mission': {'mission_pause'}, 'resume_mission': {'mission_resume'},
         'orbit': {'mission_items', 'mission_start'}, 'spiral_search': {'mission_items', 'mission_start'},
         'patrol': {'mission_items', 'mission_start'}, 'deliver': {'mission_items', 'mission_start'}}
# Either set suffices: onboard-navigation UGVs go home with a nav task (the web sends it), not RETURN_HOME.
ALT_NEEDS = {'return_home': {'nav_task'}, 'check_gap': {'nav_task'}}


def why_not(st, tool, rid):
    """Pre-hook checks shared with the planner. -> None when the robot may take `tool`, else a code:
    unknown_robot | not_allowed | no_capability | offline | battery."""
    r = st.robots.get(rid)
    if r is None:
        return 'unknown_robot'
    if r['vehicle_type'] not in tool.types:
        return 'not_allowed'
    caps = set(r['capabilities'])
    need = NEEDS.get(tool.name)
    alt = ALT_NEEDS.get(tool.name)
    if caps and need and not need <= caps and not (alt and alt <= caps):           # empty list = robot did not report capabilities: not ours to judge
        return 'no_capability'
    if not r['online']:
        return 'offline'
    if tool.motion and r['battery_pct'] is not None and r['battery_pct'] < st.cfg.min_battery_pct:
        return 'battery'
    return None


@dataclass
class Call:
    ok: bool
    kind: str          # result | proposal | stop | error
    value: dict = None
    code: str = ''
    msg: str = ''


class Harness:
    def __init__(self, st, sess=None, log='', session_id=''):
        self.st, self.sess, self.log, self.sid = st, sess, log, session_id
        self.trace, self.proposals, self.steps = [], [], []
        self._n = 0

    def _pid(self):
        if self.sess is not None:
            return self.sess.next_pid()
        self._n += 1
        return f'p{self._n}'

    def step(self, kind, name, detail='', permission='', ok=True):
        """Explanation record, in the order things happened: planner skills and harness tool calls."""
        self.steps.append(dict(kind=kind, name=name, permission=permission, detail=detail, ok=ok))

    def _done(self, tool, args, res, call, detail=''):
        self.trace.append(dict(tool=tool, permission=res[0], args=args, result=res[1]))
        self.step('tool', tool, detail or ' '.join(f'{k}={v}' for k, v in args.items() if not isinstance(v, (list, dict))), res[0] or '', call.ok)
        log_jsonl(self.log, dict(ts=time.time(), kind='tool', session=self.sid, tool=tool, permission=res[0],
                                 args=args, result=res[1]))
        return call

    def _err(self, name, perm, args, code, msg):
        from ..planner.text import hook_msg      # local: planner imports this module
        return self._done(name, args, (perm, dict(error=code, message=msg)), Call(False, 'error', None, code, msg),
                          hook_msg(code, self.st.lang, args.get('robot_id', '')) if isinstance(args, dict) else code)

    def call(self, name, args, reason='', after=()):
        tool = REGISTRY.get(name)
        if tool is None:
            return self._err(name, None, args, 'unknown_tool', f'no tool {name}')
        perm = tool.permission
        try:
            validate(tool.params, args)
            rid = args.get('robot_id')
            if rid is not None and not (perm == STOP and rid in ('all', 'team')):
                code = why_not(self.st, tool, rid) if perm == PROPOSE else ('unknown_robot' if rid not in self.st.robots else None)
                if code:
                    raise ToolError(code, f'{rid}: {code}')
            data = tool.run(self.st, args)
        except ToolError as e:
            return self._err(name, perm, args, e.code, e.msg)
        if perm == READ:
            return self._done(name, args, (perm, data), Call(True, 'result', data), reason)
        p = dict(id=self._pid(), tool=name, robot_id=data['robot_id'], args=data['args'], reason=reason, after=list(after))
        self.proposals.append(p)
        if self.sess is not None:
            self.sess.proposals[p['id']] = dict(p, status='proposed')
        return self._done(name, args, (perm, dict(proposal=p['id'])), Call(True, 'stop' if perm == STOP else 'proposal', p), reason)
