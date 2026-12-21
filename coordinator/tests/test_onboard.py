"""Ground team onboard navigation: the AI assigns explore tasks and answers only robot requests.

The command is understood by the trained team NLU (no keyword list), so these tests need the model."""
import unittest
from pathlib import Path

from orgcs_coordinator.agent import Agent
from orgcs_coordinator.config import Config
from orgcs_coordinator.interpreter import Interpreter
from tests.v2_rig import robot
from tests.test_team_nlu import MODEL

TEAM = [dict(robot_id='ugv-201', vehicle_type='ugv'), dict(robot_id='ugv-202', vehicle_type='ugv')]


def state(**over):
    rs = {r: robot(r, 'ugv', '', 10.0, 106.0) for r in ('ugv-201', 'ugv-202')}
    for k, v in over.items():
        rs[k].update(v)
    return dict(robots=list(rs.values()))


@unittest.skipUnless((Path(MODEL) / 'model.xml').exists(), 'trained team NLU not present')
class Onboard(unittest.TestCase):
    nlu = None

    def setUp(self):
        if Onboard.nlu is None:
            try:
                from orgcs_coordinator.team.nlu_model import TeamNlu
                Onboard.nlu = TeamNlu(MODEL)
            except ImportError:
                self.skipTest('openvino / tokenizers not installed')
        cfg = Config()
        self.a = Agent(cfg, Interpreter(cfg, team_nlu=Onboard.nlu))
        self.sid = self.a.create_session(dict(team=TEAM))['session_id']

    def ask(self, text, **over):
        return self.a.interpret(dict(session_id=self.sid, text=text, state=state(**over)))

    def request(self, kind, task='explore', rid='ugv-202'):
        return self.a.event(dict(session_id=self.sid, state=state(), event=dict(
            code='nav.request', robot_id=rid, attributes=dict(kind=kind, reason='blocked', task_kind=task))))

    def test_explore_command_assigns_each_ground_robot(self):
        for text in ('explore this area', 'khám phá khu vực này', 'Can you discover this area?',
                     'cho 2 xe đi dò khu này', '주변 둘러봐'):
            r = self.ask(text)
            self.assertEqual(r['outcome'], 'call')
            self.assertEqual(sorted((p['tool'], p['robot_id']) for p in r['proposals']),
                             [('explore', 'ugv-201'), ('explore', 'ugv-202')])
            self.assertTrue(r['steps'])             # the reasoning the operator sees

    def test_offline_robot_is_left_out_with_reason(self):
        r = self.ask('explore this area', **{'ugv-201': dict(online=False)})
        self.assertEqual([p['robot_id'] for p in r['proposals']], ['ugv-202'])

    def test_stuck_retries_twice_then_home(self):
        self.ask('explore this area')
        tools = [[p['tool'] for p in self.request('stuck')['proposals']] for _ in range(3)]
        self.assertEqual(tools, [['explore'], ['explore'], ['return_home']])

    def test_real_ugv_caps_still_go_home(self):
        """Real UGVs report nav_task but no RETURN_HOME (2026-12-07: 'return_home (refused) no_capability')."""
        caps = ['mission_start', 'mission_pause', 'mission_resume', 'mission_abort', 'hold', 'set_operating_mode',
                'arm', 'disarm', 'reset_local_map', 'nav_task', 'mission_items']
        over = {r: dict(capabilities=caps) for r in ('ugv-201', 'ugv-202')}
        self.a.interpret(dict(session_id=self.sid, text='explore this area', state=state(**over)))
        for _ in range(3):
            r = self.a.event(dict(session_id=self.sid, state=state(**over), event=dict(
                code='nav.request', robot_id='ugv-202', attributes=dict(kind='stuck', reason='blocked', task_kind='explore'))))
        self.assertEqual([p['tool'] for p in r['proposals']], ['return_home'])

    def test_new_command_resets_retries(self):
        self.ask('explore this area')
        self.request('stuck'), self.request('stuck')
        self.ask('explore this area')
        self.assertEqual([p['tool'] for p in self.request('stuck')['proposals']], ['explore'])

    def test_done_goes_home_and_home_is_final(self):
        self.ask('explore this area')
        self.assertEqual([p['tool'] for p in self.request('done')['proposals']], ['return_home'])
        r = self.request('done', task='return_home')
        self.assertEqual((r['outcome'], r['proposals']), ('info', []))

    def test_fault_holds_for_the_operator(self):
        self.assertEqual([p['tool'] for p in self.request('error')['proposals']], ['hold'])


if __name__ == '__main__':
    unittest.main()
