"""Change M: plan options (planner/options.py) through the real HTTP server and the planner."""
import unittest

from orgcs_coordinator.planner.options import confidence, est_time
from tests.v2_rig import AREA, TEAM, Server, harness, robots, state


class Options(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.s = Server()

    @classmethod
    def tearDownClass(cls):
        cls.s.close()

    def sid(self, team=TEAM, area=AREA):
        return self.s.post('/v2/session', dict(team=team, area=area))[1]['session_id']

    def ask(self, sid, text='giải cứu khu này', st=None, **kw):
        c, r = self.s.post('/v2/interpret', dict(session_id=sid, text=text, lang='vi', state=st or state(), **kw))
        return c, r

    def test_mixed_team_gives_three_real_plans(self):
        c, r = self.ask(self.sid())
        o = r['options']
        self.assertEqual([x['id'] for x in o], ['A', 'B', 'C'])
        self.assertEqual(o[0]['proposals'], r['proposals'])                       # Plan A is the default plan
        self.assertEqual(set(o[1]['robot_ids']), {'ugv-001', 'qd-001', 'qd-002'})  # ground only
        self.assertEqual(o[2]['robot_ids'], ['uav-001'])                           # UAV only
        self.assertEqual(len({p['id'] for x in o for p in x['proposals']}), sum(len(x['proposals']) for x in o))  # ids never clash
        for x in o:
            self.assertGreater(x['est_time_s'], 0)
            self.assertIn(x['risk'], ('low', 'medium', 'high'))
            self.assertEqual(x['confidence'], -1)
            self.assertIn('no probability', x['confidence_basis'])

    def test_risk_comes_from_state(self):
        c, r = self.ask(self.sid(), st=state(**{'uav-001': dict(mission_state='active')}))
        a, c_ = r['options'][0], r['options'][2]
        self.assertEqual(a['risk'], 'medium')
        self.assertIn('uav-001 is mid-mission', a['risk_why'])
        self.assertEqual(c_['risk'], 'medium')                                    # UAV-only: interrupted and a single robot
        self.assertIn('one robot only', c_['risk_why'])
        low = self.ask(self.sid())[1]['options'][1]
        self.assertEqual(low['risk'], 'low')

    def test_time_and_confidence_formulas(self):
        h, st = harness()
        self.assertEqual(est_time(st, [dict(id='p1', tool='hold', robot_id='uav-001', args={}, after=[])]), 0)
        far = dict(id='p1', tool='go_to', robot_id='ugv-001', args=dict(target='point:10.0,106.01', path_m=500.), after=[])
        self.assertEqual(est_time(st, [far]), 500.)                               # 500 m / 1 m/s
        wait = dict(id='p2', tool='go_to', robot_id='qd-001', args=dict(target='point:10.0,106.01', path_m=60.), after=['p1'])
        self.assertEqual(est_time(st, [far, wait]), 600.)                          # starts after p1: 500 + 60/0.6
        self.assertEqual(est_time(st, [dict(far, tool='return_home', args={})]), 0)   # unknown
        self.assertEqual(confidence('nlu', dict(kind_p=.9), 1, 2), (.45, 'NLU kind probability 0.90 x coverage 0.50'))
        self.assertEqual(confidence('nlu', dict(kind_p=.9), 3, 2)[0], .9)
        self.assertEqual(confidence('llm', {}, 1, 1)[0], -1)

    def test_select_b_swaps_proposals(self):
        sid = self.sid()
        a = self.ask(sid)[1]
        a_ids = [p['id'] for p in a['proposals']]
        c, r = self.s.post('/v2/interpret', dict(session_id=sid, select_option='b', state=state()))
        self.assertEqual(c, 200, r)
        self.assertEqual(r['proposals'], a['options'][1]['proposals'])
        self.assertEqual(r['superseded'], a_ids)
        self.assertEqual(r['options'], [])
        c, again = self.s.post('/v2/interpret', dict(session_id=sid, select_option='B', state=state()))
        self.assertEqual(c, 400)                                                  # options are spent
        r2 = self.ask(sid, 'dừng lại', )[1]
        self.assertEqual(r2['outcome'], 'stop')

    def test_select_a_is_noop_and_unknown_is_400(self):
        sid = self.sid()
        a = self.ask(sid)[1]
        c, r = self.s.post('/v2/interpret', dict(session_id=sid, select_option='A', state=state()))
        self.assertEqual((c, r['proposals'], r['superseded'], len(r['options'])), (200, a['proposals'], [], 3))
        self.assertEqual(self.s.post('/v2/interpret', dict(session_id=sid, select_option='Z', state=state()))[0], 400)

    def test_event_expires_options(self):
        sid = self.sid()
        self.ask(sid)
        # A plain map.tick (the web sends one every 3 s) changes nothing: the cards stay selectable.
        self.s.post('/v2/event', dict(session_id=sid, event=dict(robot_id='', code='map.tick', attributes={}), state=state()))
        self.assertEqual(self.s.post('/v2/interpret', dict(session_id=sid, select_option='B', state=state()))[0], 200)
        # A real event moves the world on: later options are stale.
        self.ask(sid)
        self.s.post('/v2/event', dict(session_id=sid, event=dict(robot_id='ugv-001', code='mission.completed', attributes={}), state=state()))
        self.assertEqual(self.s.post('/v2/interpret', dict(session_id=sid, select_option='B', state=state()))[0], 400)

    def test_clarify_has_no_options(self):
        sid = self.s.post('/v2/session', dict(team=TEAM, area=AREA, mode='known'))[1]['session_id']
        c, r = self.ask(sid)                              # known mode, no pin or detection: asks where
        self.assertEqual((r['outcome'], r['options']), ('clarify', []))

    def test_single_robot_team_has_no_alternative(self):
        team = TEAM[:1]
        c, r = self.ask(self.sid(team), st=dict(robots=robots()[:1], detections=[], area=AREA))
        self.assertEqual((r['outcome'], r['options']), ('call', []))

    def test_non_goal_command_has_no_options(self):
        self.assertEqual(self.ask(self.sid(), 'trạng thái đội')[1]['options'], [])


if __name__ == '__main__':
    unittest.main()

