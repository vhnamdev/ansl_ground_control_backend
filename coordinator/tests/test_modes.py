import json
import unittest
import urllib.request

from orgcs_coordinator.agent import Agent
from orgcs_coordinator.config import Config
from orgcs_coordinator.harness.geo import bbox, haversine
from orgcs_coordinator.interpreter import Interpreter
from tests.test_v2 import FakeNlu
from tests.v2_rig import AREA, DET, TEAM, Server, robots, state


def bare(**kw):
    return dict(robots=robots(), detections=kw.pop('dets', []), **kw)      # no drawn area


def half_m(poly):
    a, b, c, d = bbox(poly)
    return haversine(a, b, c, b) / 2


class Modes(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.s = Server()

    @classmethod
    def tearDownClass(cls):
        cls.s.close()

    def session(self, **kw):
        c, r = self.s.post('/v2/session', dict(team=TEAM, **kw))
        self.assertEqual(c, 200, r)
        return r['session_id']

    def ask(self, sid, text, st):
        c, r = self.s.post('/v2/interpret', dict(session_id=sid, text=text, lang='auto', state=st))
        self.assertEqual(c, 200, r)
        return r

    def event(self, sid, code, rid, st, **attrs):
        c, r = self.s.post('/v2/event', dict(session_id=sid, event=dict(robot_id=rid, code=code, attributes=attrs), state=st))
        self.assertEqual(c, 200, r)
        return r

    def test_session_validation(self):
        for bad in (dict(mode='swarm'), dict(explore_radius_m=-1), dict(explore_radius_m=2001), dict(explore_radius_m='9'),
                    dict(explore_radius_m=True)):
            self.assertEqual(self.s.post('/v2/session', dict(team=TEAM, **bad))[0], 400, bad)
        for ok in (dict(), dict(mode=''), dict(mode='known'), dict(mode='explore', explore_radius_m=2000)):
            self.session(**ok)

    def test_explore_auto_square_scouts_and_ground_holds(self):
        sid = self.session(mode='explore', explore_radius_m=300)
        r = self.ask(sid, 'giải cứu khu này', bare())
        self.assertEqual((r['outcome'], [p['tool'] for p in r['proposals']]), ('call', ['scout_area']))
        area = r['proposals'][0]['args']['area']
        self.assertAlmostEqual(half_m(area), 300, delta=3)
        self.assertEqual(r['goal']['args']['auto'], True)
        self.assertIsNotNone(r['team_map'])                  # the grid exists before any area was drawn
        self.assertEqual([x['name'] for x in r['steps'] if x['kind'] == 'skill'], ['rescue', 'explore', 'search'])

    def test_explore_default_radius_200(self):
        sid = self.session()
        r = self.ask(sid, 'rescue', bare())
        self.assertAlmostEqual(half_m(r['proposals'][0]['args']['area']), 200, delta=3)

    def test_explore_widens_when_nothing_found_up_to_cap(self):
        sid = self.session(explore_radius_m=400)
        r = self.ask(sid, 'rescue', bare())
        pid, halves = r['proposals'][0]['id'], []
        for _ in range(3):
            r = self.event(sid, 'mission.completed', 'uav-001', bare(), proposal_id=pid)
            halves += [round(half_m(p['args']['area'])) for p in r['proposals']]
            if r['proposals']:
                pid = r['proposals'][0]['id']
                self.assertIn('widening to', r['proposals'][0]['reason'])
                self.assertEqual(r['steps'][-1]['kind'], 'tool')
        self.assertEqual(halves, [800, 1000])                # then capped: no third widening
        self.assertEqual(r['proposals'], [])

    def test_no_widening_once_a_person_is_handled(self):
        sid = self.session()
        r = self.ask(sid, 'rescue', bare())
        pid = r['proposals'][0]['id']
        self.event(sid, 'detection.found', 'uav-001', bare(dets=[DET]), detection_id='det-1')
        r = self.event(sid, 'mission.completed', 'uav-001', bare(dets=[DET]), proposal_id=pid)
        self.assertEqual([p['tool'] for p in r['proposals']], [])

    def test_explore_with_drawn_area_is_unchanged(self):
        sid = self.session(mode='explore', area=AREA)
        r = self.ask(sid, 'giải cứu khu này', state())
        self.assertEqual({p['tool'] for p in r['proposals']}, {'scout_area', 'go_to'})
        self.assertNotIn('auto', r['goal']['args'])

    def test_known_without_target_asks_for_pin(self):
        sid = self.session(mode='known')
        r = self.ask(sid, 'giải cứu', bare())
        self.assertEqual((r['outcome'], r['proposals']), ('clarify', []))
        self.assertIn('ghim', r['reply'])

    def test_known_pin_scouts_60m_and_responds_with_astar(self):
        sid = self.session(mode='known')
        pin = dict(id='pin-1', lat=10.005, lon=106.005, label='person')
        r = self.ask(sid, 'giải cứu', bare(dets=[pin]))
        by = {p['tool']: p for p in r['proposals'] if p['tool'] == 'scout_area'}
        self.assertAlmostEqual(half_m(by['scout_area']['args']['area']), 30, delta=1)
        gos = [p for p in r['proposals'] if p['tool'] == 'go_to']
        self.assertEqual({p['robot_id'] for p in gos}, {'qd-001', 'ugv-001'})
        self.assertTrue(all(p['args']['path'] and 'A*' in p['reason'] for p in gos))
        self.assertEqual([x['name'] for x in r['steps'] if x['kind'] == 'skill'], ['rescue', 'locate', 'search', 'respond'])
        self.assertIsNotNone(r['team_map'])

    def test_known_coordinates_in_sentence_vi_en_ko(self):
        for text in ('giải cứu nạn nhân ở 10.005, 106.005', 'rescue the victim at 10.005 106.005', '10.005, 106.005 피해자 구조해'):
            r = self.ask(self.session(mode='known'), text, bare())
            self.assertEqual(r['outcome'], 'call', text)
            self.assertEqual({p['tool'] for p in r['proposals']}, {'scout_area', 'go_to'}, text)
            self.assertEqual(r['proposals'][-1]['args']['target'], 'point:10.005,106.005')

    def test_nlu_and_steps_shape(self):
        sid = self.session(area=AREA)
        r = self.ask(sid, 'giải cứu khu này', state())
        self.assertEqual(r['nlu'], dict(source='parser', lang='vi', kind='task', confidence=1.0, acts=[], slots=[]))
        self.assertEqual(r['steps'][0], dict(kind='skill', name='rescue', permission='', detail=r['steps'][0]['detail'], ok=True))
        self.assertTrue(r['steps'][0]['detail'])
        tools = [x for x in r['steps'] if x['kind'] == 'tool']
        self.assertEqual(len(tools), len(r['trace']))
        self.assertTrue(all(x['permission'] == 'PROPOSE' and x['ok'] and x['detail'] for x in tools))
        names = [x['name'] for x in r['steps']]
        self.assertLess(names.index('search'), names.index('scout_area'))           # interleaved, in order
        self.assertLess(names.index('scout_area'), names.index('advance'))
        self.assertIsNone(self.event(sid, 'robot.online', 'uav-001', state())['nlu'])

    def test_refused_tool_call_is_not_ok(self):
        sid = self.session(area=AREA)
        r = self.ask(sid, 'qd-001 go to det-1', state([DET], **{'qd-001': dict(battery_pct=10)}))
        self.assertEqual([(x['name'], x['permission'], x['ok']) for x in r['steps']], [('go_to', 'PROPOSE', False)])

    def test_question_steps_and_stop(self):
        sid = self.session(area=AREA)
        r = self.ask(sid, 'trạng thái cả đội', state())
        self.assertEqual([(x['kind'], x['name']) for x in r['steps']], [('tool', 'get_team'), ('skill', 'answer')])
        r = self.ask(sid, 'dừng lại', state())
        self.assertEqual((r['nlu']['source'], r['nlu']['kind']), ('stop_rule', 'stop'))
        self.assertEqual([(x['name'], x['permission']) for x in r['steps']], [('stop', 'STOP')])

    def test_obstacle_records_map_and_reroute(self):
        sid = self.session(area=AREA)
        self.ask(sid, 'rescue', state())
        poly = '10.0045,106.0045;10.0045,106.0055;10.0055,106.0055;10.0055,106.0045'
        r = self.event(sid, 'obstacle.found', 'uav-001', state(), obstacle_id='o1', polygon=poly)
        self.assertEqual([x['name'] for x in r['steps'] if x['kind'] == 'skill'][:2], ['map', 'reroute'])

    def test_catalog(self):
        for lang in ('vi', 'en', 'ko'):
            with urllib.request.urlopen(self.s.base + '/v2/catalog?lang=' + lang) as f:
                c = json.load(f)
            self.assertEqual({t['name'] for t in c['tools']}, {'check_gap', 'get_area', 'get_robot', 'get_team', 'go_to', 'hold', 'estimate_eta',
                             'survey_area', 'stop', 'list_detections', 'nearest', 'return_home', 'scout_area', 'explore', 'takeoff', 'land', 'pause_mission', 'resume_mission', 'orbit', 'spiral_search', 'patrol', 'deliver'})
            self.assertEqual({'name', 'description', 'permission', 'vehicle_types'}, set(c['tools'][0]))
            self.assertTrue(set('rescue search explore locate respond advance follow reroute regroup recall hold_all map answer'.split())
                            <= {s['name'] for s in c['skills']})
            self.assertTrue(all(s['description'] and isinstance(s['tools'], list) for s in c['skills']))
        with urllib.request.urlopen(self.s.base + '/v2/catalog?lang=vi') as f:
            vi = json.load(f)
        self.assertIn('Đề xuất', {t['name']: t for t in vi['tools']}['hold']['description'])


class NluBlock(unittest.TestCase):
    def test_nlu_source_carries_kind_acts_slots(self):
        pred = dict(kind='task', kind_p=.97, acts={'hold': .99, 'rescue': .02}, spans=[dict(tag='ROBOT', text='qd-001', start=0, end=6, p=.99)])
        a = Agent(Config(), Interpreter(Config(), team_nlu=FakeNlu(pred)))
        sid = a.create_session(dict(team=TEAM, area=AREA))['session_id']
        r = a.interpret(dict(session_id=sid, text='qd-001 đứng im đi', state=state()))
        self.assertEqual(r['nlu'], dict(source='nlu', lang='vi', kind='task', confidence=.97,
                                         acts=[dict(name='hold', score=.99)], slots=[dict(text='qd-001', label='ROBOT')]))
