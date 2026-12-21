import os
from dataclasses import dataclass, field

DEFAULT_SPEEDS = {'uav': 5.0, 'ugv': 1.0, 'quadruped': 0.6}      # cruise m/s per vehicle type


def _speeds(s):
    out = dict(DEFAULT_SPEEDS)
    for kv in filter(None, s.split(',')):
        k, _, v = kv.partition('=')
        out[k.strip()] = float(v)
    return out


@dataclass
class Config:
    addr: str = '127.0.0.1:8095'
    nlu_model: str = ''        # OpenVINO model dir of the UGV NLU; empty = NLU off
    llm_model: str = ''        # ollama model name; empty = LLM fallback off
    ollama_url: str = 'http://127.0.0.1:11434'
    log: str = ''              # JSONL path; empty = no logging
    team_nlu_model: str = ''   # OpenVINO dir of the team NLU (training/team); empty = off
    min_battery_pct: float = 30.0                      # planner: below this a robot gets no motion task
    speeds: dict = field(default_factory=lambda: dict(DEFAULT_SPEEDS))
    stt: str = 'on'            # 'off' disables /v2/transcribe (503)
    stt_model: str = 'large-v3-turbo'
    map_sensor_m: float = 30.0                         # map agent: ground radius the scout UAV sees
    nlu_first: bool = True     # a decisive team-NLU reading answers without the LLM
    nlu_first_min: float = 0.99                        # decisive = kind, every act, every span at least this sure (eval 2026-12-14)

    @classmethod
    def from_env(cls, env=os.environ):
        g = lambda k, d='': env.get('ORGCS_COORD_' + k, d)   # noqa: E731
        return cls(g('ADDR', cls.addr), g('NLU_MODEL'), g('LLM_MODEL'), g('OLLAMA_URL', cls.ollama_url), g('LOG'),
                   g('TEAM_NLU_MODEL'), float(g('MIN_BATTERY', '30')), _speeds(g('SPEEDS')),
                   g('STT', 'on'), g('STT_MODEL', 'large-v3-turbo'), cls.map_sensor_m,
                   g('NLU_FIRST', '1').lower() not in ('0', 'off', 'false', 'no'), float(g('NLU_FIRST_MIN', '0.99')))
