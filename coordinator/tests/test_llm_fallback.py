"""LLM fallback: sentences the NLU/parser do not understand go to the local LLM, which only picks known acts."""
import unittest

from orgcs_coordinator.agent import Agent
from orgcs_coordinator.config import Config
from orgcs_coordinator.interpreter import Interpreter
from tests.v2_rig import robot

TEAM = [dict(robot_id='ugv-201', vehicle_type='ugv'), dict(robot_id='uav-001', vehicle_type='uav')]
ODD = 'xyzzy plugh frobnicate'          # nothing the parser knows


def state():
    return dict(robots=[robot('ugv-201', 'ugv', '', 10.0, 106.0), robot('uav-001', 'uav', '', 10.0, 106.0)])


class Fallback(unittest.TestCase):
    def agent(self, answer):
        self.seen = []

        def llm(messages, schema):
            self.seen.append(messages)
            if isinstance(answer, Exception):
                raise answer
            return answer
        cfg = Config()
        a = Agent(cfg, Interpreter(cfg, llm=llm))
        return a, a.create_session(dict(team=TEAM))['session_id']

    def ask(self, answer, text=ODD):
        a, sid = self.agent(answer)
        return a.interpret(dict(session_id=sid, text=text, state=state()))

    def test_llm_maps_to_a_known_act(self):
        r = self.ask(dict(intents=[dict(act='return_home', robot='ugv-201', target='')], reply='ugv-201 goes home.'))
        self.assertEqual(r['outcome'], 'call')
        self.assertEqual([(p['tool'], p['robot_id']) for p in r['proposals']], [('return_home', 'ugv-201')])
        self.assertEqual(r['nlu']['source'], 'llm')
        self.assertIn('ugv-201', self.seen[0][0]['content'])         # the team is in the prompt

    def test_invented_robot_asks_back(self):
        r = self.ask(dict(intents=[dict(act='hold', robot='ugv-999', target='')], reply='Which robot?'))
        self.assertEqual((r['outcome'], r['proposals']), ('clarify', []))
        self.assertIn('ugv-999 is not in this team', r['reply'])

    def test_no_intent_explains(self):
        r = self.ask(dict(intents=[], reply='No robot here can recognise a red car.'))
        self.assertEqual(r['outcome'], 'clarify')
        self.assertEqual(r['reply'], 'No robot here can recognise a red car.')

    def test_llm_down_keeps_old_answer(self):
        r = self.ask(OSError('connection refused'))
        self.assertIn(r['outcome'], ('clarify', 'refuse'))
        self.assertEqual(r['proposals'], [])


if __name__ == '__main__':
    unittest.main()


from pathlib import Path
from tests.test_team_nlu import MODEL


@unittest.skipUnless((Path(MODEL) / 'model.xml').exists(), 'trained team NLU not present')
class Partial(unittest.TestCase):
    """2026-12-07: the NLU read only 'explore' out of a 3-step request and silently dropped TARGET='the victim'."""
    SENT = 'I want you explore this area, after explore finish please find the red car and safe the victim'
    GROUND = [dict(robot_id='ugv-201', vehicle_type='ugv'), dict(robot_id='ugv-202', vehicle_type='ugv')]

    def setUp(self):
        from orgcs_coordinator.team.nlu_model import TeamNlu
        try:
            self.nlu = TeamNlu(MODEL)
        except ImportError:
            self.skipTest('openvino / tokenizers not installed')
        self.calls = []

    def run_text(self, text, answer):
        def llm(messages, schema):
            self.calls.append(messages)
            if isinstance(answer, Exception):
                raise answer
            return answer
        cfg = Config()
        a = Agent(cfg, Interpreter(cfg, team_nlu=self.nlu, llm=llm))
        sid = a.create_session(dict(team=self.GROUND))['session_id']
        st = dict(robots=[robot('ugv-201', 'ugv', '', 10.0, 106.0), robot('ugv-202', 'ugv', '', 10.0, 106.0)])
        return a.interpret(dict(session_id=sid, text=text, state=st))

    def test_llm_reads_every_command_with_the_nlu_hint(self):
        note = 'Both robots explore; finding a victim needs a UAV camera, which this team lacks.'
        r = self.run_text(self.SENT, dict(kind='command', intents=[dict(act='scout_area', robot='', target='')], reply=note))
        self.assertEqual(len(self.calls), 1)
        self.assertIn('A fast classifier read this sentence as', self.calls[0][0]['content'])
        self.assertEqual(r['nlu']['source'], 'llm')
        self.assertEqual(sorted(p['tool'] for p in r['proposals']), ['explore', 'explore'])
        self.assertTrue(r['reply'].startswith(note))

    def test_question_never_becomes_an_action(self):
        r = self.run_text('what is ugv-201 doing', dict(kind='question', intents=[dict(act='scout_area', robot='', target='')],
                                                         reply='ugv-201 is parked.'))
        self.assertEqual(r['proposals'], [])
        self.assertNotIn('parked', r['reply'])          # never the model's guess about live state

    def test_llm_down_falls_back_to_the_nlu(self):
        r = self.run_text('explore this area', OSError('ollama down'))
        self.assertIn(r['nlu']['source'], ('nlu', 'parser'))
        self.assertEqual(sorted(p['tool'] for p in r['proposals']), ['explore', 'explore'])


class NoDetector(unittest.TestCase):
    def test_rescue_without_uav_warns(self):
        from types import SimpleNamespace as NS
        from orgcs_coordinator.team.llm_intents import llm_intents
        from orgcs_coordinator.team.model import Ctx, Robot
        st = NS(robots={'ugv-201': dict(robot_id='ugv-201', vehicle_type='ugv')})
        ctx = Ctx([Robot('ugv-201', 'ugv', '')], [], [], 'en')
        from orgcs_coordinator.team.llm_intents import detector_note
        twice = [dict(act='rescue', robot='', target='')] * 2
        its, note = llm_intents(lambda m, s: dict(intents=twice, reply='Searching.'), 'find the victim', ctx, st)
        self.assertEqual([i.name for i in its], ['rescue'])          # repeated act collapsed
        both = [dict(act='scout_area', robot='', target=''), dict(act='rescue', robot='all', target='')]
        its2, _ = llm_intents(lambda m, s: dict(intents=both, reply=''), 'x', ctx, st)
        self.assertEqual([i.name for i in its2], ['rescue'])         # rescue already scouts
        self.assertIn('no robot in this team has an object detector', detector_note(its, st, 'en'))
        st.robots['uav-001'] = dict(robot_id='uav-001', vehicle_type='uav')
        self.assertEqual(detector_note(its, st, 'en'), '')


class NluFirst(unittest.TestCase):
    """2026-12-14: a decisive NLU reading answers alone; the LLM reads the rest."""
    def run_text(self, text, pred, answer=None, cfg=None):
        self.calls = []

        class Nlu:
            thresholds = None
            def predict(self, t):
                return dict(pred, text=t)

        def llm(messages, schema):
            self.calls.append(messages)
            if isinstance(answer, Exception):
                raise answer
            return answer or dict(kind='command', intents=[dict(act='hold', robot='', target='')], reply='')
        cfg = cfg or Config(llm_model='x')
        a = Agent(cfg, Interpreter(cfg, team_nlu=Nlu(), llm=llm))
        sid = a.create_session(dict(team=TEAM))['session_id']
        return a.interpret(dict(session_id=sid, text=text, state=state()))

    SURE = dict(kind='task', kind_p=.999, acts={'hold': .999, 'return_home': .001}, spans=[dict(tag='ROBOT', text='ugv-201', start=0, end=7, p=.999)])
    UNSURE = dict(SURE, acts={'hold': .999, 'return_home': .5})

    def test_decisive_nlu_skips_the_llm(self):
        r = self.run_text('ugv-201 hold', self.SURE)
        self.assertEqual(self.calls, [])
        self.assertEqual(r['nlu']['source'], 'nlu')
        self.assertTrue(r['proposals'])

    def test_ambiguous_act_goes_to_the_llm(self):
        r = self.run_text('ugv-201 hold', self.UNSURE)
        self.assertEqual(len(self.calls), 1)
        self.assertEqual(r['nlu']['source'], 'llm')

    def test_low_span_or_kind_goes_to_the_llm(self):
        self.run_text('ugv-201 hold', dict(self.SURE, spans=[dict(self.SURE['spans'][0], p=.9)]))
        self.assertEqual(len(self.calls), 1)
        self.run_text('ugv-201 hold', dict(self.SURE, kind_p=.95))
        self.assertEqual(len(self.calls), 1)          # calls restart per run

    def test_switched_off_uses_the_llm(self):
        self.run_text('ugv-201 hold', self.SURE, cfg=Config(llm_model='x', nlu_first=False))
        self.assertEqual(len(self.calls), 1)

    def test_llm_down_keeps_the_nlu_answer(self):
        r = self.run_text('ugv-201 hold', self.UNSURE, OSError('ollama down'))
        self.assertEqual(r['nlu']['source'], 'nlu')
        self.assertTrue(r['proposals'])

    def test_stop_stays_the_stop_rule(self):
        r = self.run_text('stop', self.SURE)
        self.assertEqual(self.calls, [])
        self.assertEqual(r['nlu']['source'], 'stop_rule')

    def test_env_config(self):
        c = Config.from_env({'ORGCS_COORD_NLU_FIRST': '0', 'ORGCS_COORD_NLU_FIRST_MIN': '0.95'})
        self.assertEqual((c.nlu_first, c.nlu_first_min), (False, 0.95))
        c = Config.from_env({})
        self.assertEqual((c.nlu_first, c.nlu_first_min), (True, 0.99))
