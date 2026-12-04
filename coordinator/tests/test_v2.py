import os
import tempfile
import unittest

from orgcs_coordinator.agent import Agent
from orgcs_coordinator.config import Config
from orgcs_coordinator.interpreter import Interpreter
from orgcs_coordinator.planner.constraints import parse_constraints
from orgcs_coordinator.planner.session import Store
from tests.v2_rig import AREA, DET, TEAM, Server, robots, state


class Http(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.s = Server()

    @classmethod
    def tearDownClass(cls):
        cls.s.close()

    def session(self):
        return self.s.post('/v2/session', dict(team=TEAM, area=AREA))[1]['session_id']

    def ask(self, sid, text, st=None, lang='auto'):
        c, r = self.s.post('/v2/interpret', dict(session_id=sid, text=text, lang=lang, state=st or state()))
        self.assertEqual(c, 200, r)
        return r

    def event(self, sid, code, rid='', st=None, **attrs):
        c, r = self.s.post('/v2/event', dict(session_id=sid, event=dict(robot_id=rid, code=code, attributes=attrs), state=st or state()))
        self.assertEqual(c, 200, r)
        return r

    def test_rescue_end_to_end(self):
        sid = self.session()
        r = self.ask(sid, 'giải cứu khu này')
        self.assertEqual((r['outcome'], r['goal']['name'], r['source']), ('call', 'rescue', 'parser'))
        p, lead, *follow = r['proposals']           # the UAV scouts; the UGV leads the ground team in, quadrupeds follow
        self.assertEqual((p['tool'], p['robot_id'], p['after']), ('scout_area', 'uav-001', []))
        self.assertEqual((lead['tool'], lead['robot_id']), ('go_to', 'ugv-001'))
        self.assertEqual({(f['robot_id'], tuple(f['after'])) for f in follow}, {('qd-001', (lead['id'],)), ('qd-002', (lead['id'],))})
        self.assertIn('A*', lead['reason'])
        self.assertIn('ETA', p['reason'])
        self.assertEqual(r['trace'][0]['permission'], 'PROPOSE')
        self.assertEqual({'id', 'label', 'children', 'status'}, set(r['plan']['tree'][0]))
        # a detection shows up
        st = state([DET])
        r = self.event(sid, 'detection.found', 'uav-001', st, detection_id='det-1')
        self.assertEqual(r['outcome'], 'call')
        by = {p['robot_id']: p for p in r['proposals']}
        self.assertEqual(set(by), {'qd-001', 'ugv-001'})
        self.assertEqual(by['ugv-001']['after'], [by['qd-001']['id']])
        self.assertTrue(all('ETA' in p['reason'] and 'det-1' in p['reason'] for p in by.values()))
        # same detection again: no duplicate
        r2 = self.event(sid, 'detection.found', 'uav-001', st, detection_id='det-1')
        self.assertEqual(r2['proposals'], [])
        # the approach robot drops off line: reassigned, old proposal superseded, supply re-linked
        st2 = state([DET], **{'qd-001': dict(online=False)})
        r3 = self.event(sid, 'robot.offline', 'qd-001', st2)
        by3 = {p['robot_id']: p for p in r3['proposals']}
        self.assertEqual(set(by3), {'qd-002', 'ugv-001'})
        self.assertIn(by['qd-001']['id'], r3['superseded'])
        self.assertIn(by['ugv-001']['id'], r3['superseded'])
        self.assertEqual(by3['ugv-001']['after'], [by3['qd-002']['id']])
        self.assertIn('qd-001', by3['qd-002']['reason'])
        self.assertIn('offline', by3['qd-002']['reason'])

    def test_rescue_uav_battery_low_falls_back_to_ground_survey(self):
        sid = self.session()
        r = self.ask(sid, 'rescue this area', state(**{'uav-001': dict(battery_pct=20)}))
        self.assertEqual({p['tool'] for p in r['proposals']}, {'survey_area'})
        self.assertEqual(len(r['proposals']), 3)
        self.assertTrue(all(p['robot_id'] != 'uav-001' for p in r['proposals']))
        self.assertIn('battery below 30%', r['proposals'][0]['reason'])
        # a surveying robot fails: its strip goes to another free robot... none free -> blocked, not duplicated
        r = self.event(sid, 'mission.failed', 'ugv-001', state(**{'uav-001': dict(battery_pct=20)}))
        self.assertEqual(r['proposals'], [])
        self.assertIn('blocked', repr(r['plan']))

    def test_uav_battery_dropping_replans_scout_to_ground(self):
        sid = self.session()
        self.ask(sid, 'rescue the area')
        r = self.event(sid, 'battery.low', 'uav-001', state(**{'uav-001': dict(battery_pct=18)}))
        self.assertEqual({p['tool'] for p in r['proposals']}, {'survey_area'})
        self.assertEqual(len(r['superseded']), 4)          # the scout and the 3 advancing ground robots (now surveying)

    def test_non_person_detection_ignored(self):
        sid = self.session()
        self.ask(sid, 'rescue')
        r = self.event(sid, 'detection.found', 'uav-001', state([dict(DET, id='car-1', label='car')]), detection_id='car-1')
        self.assertEqual(r['proposals'], [])

    def test_stop_first_and_cancels(self):
        sid = self.session()
        self.ask(sid, 'rescue')
        r = self.ask(sid, 'dừng lại')
        self.assertEqual((r['outcome'], r['source'], r['proposals'][0]['tool'], r['proposals'][0]['robot_id']), ('stop', 'stop_rule', 'stop', 'all'))
        self.assertEqual(r['trace'][0]['permission'], 'STOP')
        self.assertEqual(r['goal']['name'], None)
        self.assertEqual(len(r['superseded']), 4)
        self.assertIn('cancelled', repr(r['plan']))

    def test_direct_tools_through_harness(self):
        sid = self.session()
        r = self.ask(sid, 'qd-001 go to det-1', state([DET]))
        self.assertEqual([(p['tool'], p['robot_id'], p['args']) for p in r['proposals']], [('go_to', 'qd-001', {'target': 'detection:det-1'})])
        r = self.ask(sid, 'uav-001 giữ vị trí')
        self.assertEqual(r['proposals'][0]['tool'], 'hold')
        r = self.ask(sid, 'uav-001 scout the area')
        self.assertEqual(r['proposals'][0]['tool'], 'scout_area')
        # hooks apply: offline robot and low battery are refused, nothing proposed
        r = self.ask(sid, 'qd-001 go to det-1', state([DET], **{'qd-001': dict(online=False)}))
        self.assertEqual((r['outcome'], r['proposals']), ('refuse', []))
        r = self.ask(sid, 'qd-001 go to det-1', state([DET], **{'qd-001': dict(battery_pct=10)}))
        self.assertEqual((r['outcome'], r['proposals']), ('refuse', []))
        self.assertEqual(r['trace'][0]['result']['error'], 'battery')

    def test_goals_from_text(self):
        sid = self.session()
        r = self.ask(sid, 'thu hồi')
        self.assertEqual((r['goal']['name'], {p['tool'] for p in r['proposals']}), ('recall', {'return_home'}))
        r = self.ask(sid, 'hold all')
        self.assertEqual((r['goal']['name'], len(r['proposals'])), ('hold_all', 4))
        r = self.ask(sid, 'regroup at 10.5, 106.5')
        self.assertEqual(r['goal']['name'], 'regroup')
        self.assertEqual({p['robot_id'] for p in r['proposals']}, {'ugv-001', 'qd-001', 'qd-002'})
        r = self.ask(self.session(), 'send someone to the victim', state([DET]))     # fresh: regroup left the ground robots busy
        self.assertEqual((r['goal']['name'], r['proposals'][0]['robot_id']), ('respond', 'qd-001'))

    def test_questions_are_read_only(self):
        sid = self.session()
        r = self.ask(sid, 'trạng thái cả đội')
        self.assertEqual((r['outcome'], r['proposals'], r['trace'][0]['permission']), ('answer', [], 'READ'))
        self.assertIn('uav-001', r['reply'])
        r = self.ask(sid, 'xe nào gần nạn nhân nhất', state([DET]))
        self.assertEqual((r['outcome'], r['trace'][0]['tool']), ('answer', 'nearest'))
        self.assertIn('Gần', r['reply'])
        self.assertIn('uav-001', r['reply'])               # UAV: 5 m/s beats every ground robot
        r = self.ask(sid, 'how long for qd-001 to reach the victim', state([DET]))
        self.assertEqual(r['trace'][0]['tool'], 'estimate_eta')
        self.assertIn('qd-001', r['reply'])
        r = self.ask(sid, 'list detections', state([DET]))
        self.assertIn('det-1', r['reply'])
        self.assertEqual(self.ask(sid, 'what is the nearest', state([DET]))['outcome'], 'clarify')

    def test_constraints_via_text(self):
        sid = self.session()
        r = self.ask(sid, 'rescue the area, exclude uav-001')
        self.assertEqual(r['goal']['constraints'], {'exclude': ['uav-001']})
        self.assertEqual({p['tool'] for p in r['proposals']}, {'survey_area'})
        r = self.ask(sid, 'giải cứu khu này chỉ dùng uav')
        self.assertEqual({p['tool'] for p in r['proposals']}, {'scout_area'})
        r = self.ask(sid, 'send someone to the victim, prefer ugv-001', state([DET]))
        self.assertEqual(r['goal']['constraints'], {'prefer': ['ugv-001']})
        self.assertIn('ugv-001', {p['robot_id'] for p in r['proposals']})

    def test_unclear_and_chat(self):
        sid = self.session()
        self.assertEqual(self.ask(sid, 'robot làm gì đó đi')['outcome'], 'clarify')
        self.assertEqual(self.ask(sid, 'hôm nay trời đẹp quá')['outcome'], 'refuse')
        self.assertEqual(self.ask(sid, 'ok')['outcome'], 'refuse')

    def test_errors(self):
        c, _ = self.s.post('/v2/interpret', dict(session_id='nope', text='x', state={}))
        self.assertEqual(c, 404)
        sid = self.session()
        self.assertEqual(self.s.post('/v2/interpret', dict(session_id=sid, state={}))[0], 400)
        self.assertEqual(self.s.post('/v2/interpret', dict(session_id=sid, text='rescue', state=dict(detections=[{'id': 1}])))[0], 400)
        self.assertEqual(self.s.post('/v2/event', dict(session_id=sid, event={}, state={}))[0], 400)
        self.assertEqual(self.s.post('/v2/session', dict(team=[dict(robot_id='a', vehicle_type='uav'), dict(robot_id='a', vehicle_type='uav')]))[0], 400)
        self.assertEqual(self.s.post('/v2/session', dict(team=TEAM, area=[[1, 2]]))[0], 400)

    def test_v1_unchanged(self):
        c, r = self.s.post('/v1/interpret', dict(text='giải cứu khu này', team=TEAM, area=AREA))
        self.assertEqual((c, r['outcome'], r['skill']), (200, 'call', 'rescue'))
        self.assertEqual(r['tasks'][0]['tool'], 'scout_area')

    def test_log_has_tool_rows(self):
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, 'l.jsonl')
            s = Server(Config(addr='127.0.0.1:0', log=p))
            try:
                sid = s.post('/v2/session', dict(team=TEAM, area=AREA))[1]['session_id']
                s.post('/v2/interpret', dict(session_id=sid, text='rescue', state=state()))
            finally:
                s.close()
            rows = [__import__('json').loads(x) for x in open(p)]
            self.assertEqual([r.get('kind') for r in rows], [None] + ['tool'] * 4 + [None])


class FakeNlu:
    """Stand-in for the retrained model: returns whatever pred it is given."""

    def __init__(self, pred):
        self.pred = pred

    def predict(self, text):
        return dict(self.pred, text=text)


class NluFirst(unittest.TestCase):
    def agent(self, pred):
        interp = Interpreter(Config(), team_nlu=FakeNlu(pred))
        a = Agent(Config(), interp)
        return a, a.create_session(dict(team=TEAM, area=AREA))['session_id']

    def test_nlu_before_parser_maps_to_goal(self):
        a, sid = self.agent(dict(kind='skill', kind_p=.99, acts={'recall': .99}, spans=[]))
        r = a.interpret(dict(session_id=sid, text='gom hết về đi', state=state()))      # the parser would not understand this
        self.assertEqual((r['source'], r['goal']['name']), ('nlu', 'recall'))

    def test_nlu_task_chain_links_proposals(self):
        a, sid = self.agent(dict(kind='task', kind_p=.99, acts={'hold': .99, 'return_home': .99}, spans=[
            dict(tag='ROBOT', text='qd-001', start=0, end=6, p=.99), dict(tag='ROBOT', text='qd-001', start=16, end=22, p=.99)]))
        r = a.interpret(dict(session_id=sid, text='qd-001 hold rồi qd-001 return home', state=state()))
        self.assertEqual([p['tool'] for p in r['proposals']], ['hold', 'return_home'])
        self.assertEqual(r['proposals'][1]['after'], [r['proposals'][0]['id']])

    def test_half_understood_chain_offers_nothing(self):
        a, sid = self.agent(dict(kind='task', kind_p=.99, acts={'hold': .99, 'return_home': .99}, spans=[
            dict(tag='ROBOT', text='qd-001', start=0, end=6, p=.99)]))
        r = a.interpret(dict(session_id=sid, text='qd-001 hold rồi return home', state=state()))      # 2nd clause names nobody
        self.assertEqual((r['outcome'], r['proposals']), ('clarify', []))

    def test_low_confidence_falls_to_parser(self):
        a, sid = self.agent(dict(kind='task', kind_p=.3, acts={}, spans=[]))
        r = a.interpret(dict(session_id=sid, text='thu hồi', state=state()))
        self.assertEqual((r['source'], r['goal']['name']), ('parser', 'recall'))

    def test_stop_rule_beats_nlu(self):
        a, sid = self.agent(dict(kind='task', kind_p=.99, acts={'hold': .99}, spans=[]))
        self.assertEqual(a.interpret(dict(session_id=sid, text='stop', state=state()))['source'], 'stop_rule')

    def test_nlu_stop(self):
        a, sid = self.agent(dict(kind='stop', kind_p=.9, acts={}, spans=[]))
        r = a.interpret(dict(session_id=sid, text='hãy tạm ngưng mọi thứ', state=state()))
        self.assertEqual((r['outcome'], r['proposals'][0]['tool']), ('stop', 'stop'))


class Constraints(unittest.TestCase):
    def test_words(self):
        self.assertEqual(parse_constraints('giải cứu, ưu tiên ugv-001')[0], {'prefer': ['ugv-001']})
        self.assertEqual(parse_constraints('giải cứu trừ uav-001 và qd-002')[0], {'exclude': ['uav-001', 'qd-002']})
        self.assertEqual(parse_constraints('không dùng drone')[0], {'exclude': ['uav']})
        self.assertEqual(parse_constraints('search, only quadruped')[0], {'only': ['quadruped']})
        self.assertEqual(parse_constraints('use scout first, prefer scout')[0], {'prefer': ['scout']})
        self.assertEqual(parse_constraints('ugv-001 우선으로 구조해')[0], {'prefer': ['ugv-001']})
        self.assertEqual(parse_constraints('드론 제외하고 구조해')[0], {'exclude': ['uav']})
        self.assertEqual(parse_constraints('ugv만 써')[0], {'only': ['ugv']})
        self.assertEqual(parse_constraints('send qd-001 to det-1')[0], {})
        self.assertEqual(parse_constraints('giải cứu khu này')[1], 'giải cứu khu này')
        self.assertEqual(parse_constraints('giải cứu khu này, ưu tiên ugv-001')[1], 'giải cứu khu này,')


class Sessions(unittest.TestCase):
    def test_ttl_and_cap(self):
        now = [0.]
        st = Store(ttl=100, cap=3, clock=lambda: now[0])
        a = st.create([], [])
        now[0] = 1
        b = st.create([], [])
        now[0] = 2
        st.create([], [])
        now[0] = 3
        st.create([], [])                       # over the cap: the least recently used (a) goes
        with self.assertRaises(KeyError):
            st.get(a.id)
        self.assertIs(st.get(b.id), b)
        now[0] = 500                            # expired
        with self.assertRaises(KeyError):
            st.get(b.id)
