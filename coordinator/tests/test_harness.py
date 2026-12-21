import importlib.util
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

from orgcs_coordinator.config import Config
from orgcs_coordinator.harness import PROPOSE, READ, REGISTRY, STOP, Harness, State
from tests.v2_rig import AREA, DET, TEAM, harness, robots


class Registry(unittest.TestCase):
    def test_tools_declared(self):
        self.assertEqual(set(REGISTRY), {'check_gap', 'get_team', 'get_robot', 'list_detections', 'get_area', 'estimate_eta', 'nearest',
                                         'scout_area', 'survey_area', 'go_to', 'hold', 'return_home', 'stop', 'explore', 'takeoff', 'land', 'pause_mission', 'resume_mission', 'orbit', 'spiral_search', 'patrol', 'deliver'})
        for t in REGISTRY.values():
            self.assertIn(t.permission, (READ, PROPOSE, STOP))
            self.assertTrue(t.description and t.params['type'] == 'object')
            self.assertEqual(set(t.phrases), {'vi', 'en', 'ko'}, t.name)
            self.assertTrue(all(t.phrases[k] for k in ('vi', 'en', 'ko')))
        self.assertEqual({n for n, t in REGISTRY.items() if t.permission == PROPOSE},
                         {'scout_area', 'survey_area', 'go_to', 'hold', 'return_home', 'explore', 'check_gap', 'takeoff', 'land', 'pause_mission', 'resume_mission', 'orbit', 'spiral_search', 'patrol', 'deliver'})

    def test_generate_pulls_phrases(self):
        spec = importlib.util.spec_from_file_location('gen', Path(__file__).resolve().parents[1] / 'training/team/generate.py')
        gen = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(gen)
        ph = gen.registry_phrases()
        self.assertEqual(set(ph), set(REGISTRY))
        import random
        rng = random.Random(0)
        for name, by_lang in ph.items():
            for lang, templates in by_lang.items():
                for t in templates:
                    self.assertNotRegex(t, r'\{(ROBOT|AREA|TARGET|TEAM)\}')
                    text, _ = gen.render(rng, t, gen.Fill(rng, lang))        # every converted template renders
                    self.assertTrue(text.strip())
        self.assertIn('{R} quét {A}', ph['scout_area']['vi'])


class Tools(unittest.TestCase):
    def setUp(self):
        self.h, self.st = harness(dets=[DET])

    def test_get_team_and_robot(self):
        c = self.h.call('get_team', {})
        self.assertEqual((c.kind, len(c.value['robots'])), ('result', 4))
        r = self.h.call('get_robot', {'robot_id': 'qd-001'}).value
        self.assertEqual((r['vehicle_type'], r['battery_pct']), ('quadruped', 80))
        self.assertEqual(self.h.call('get_robot', {'robot_id': 'nobody'}).code, 'unknown_robot')

    def test_list_detections_and_area(self):
        self.assertEqual(self.h.call('list_detections', {}).value['detections'][0]['id'], 'det-1')
        a = self.h.call('get_area', {}).value
        self.assertAlmostEqual(a['area_m2'], 1.2e6, delta=1e5)       # 0.01 deg square ~ 1.1 km x 1.1 km
        self.assertEqual(len(a['center']), 2)
        h2 = Harness(State(TEAM, {}, [], Config()))
        self.assertEqual(h2.call('get_area', {}).code, 'no_area')

    def test_eta_and_nearest(self):
        e = self.h.call('estimate_eta', {'robot_id': 'qd-001', 'target': 'detection:det-1'}).value
        self.assertAlmostEqual(e['eta_s'], e['distance_m'] / 0.6, delta=.5)
        self.assertEqual(self.h.call('estimate_eta', {'robot_id': 'qd-001', 'target': 'detection:zzz'}).code, 'bad_target')
        n = self.h.call('nearest', {'target': 'point:10.005,106.005', 'types': ['ugv', 'quadruped']}).value['ranking']
        self.assertEqual([x['robot_id'] for x in n], sorted([x['robot_id'] for x in n], key=lambda i: next(y['eta_s'] for y in n if y['robot_id'] == i)))
        self.assertEqual({x['vehicle_type'] for x in n}, {'ugv', 'quadruped'})
        # UAV (5 m/s) beats the ground robots over the same distance
        self.assertEqual(self.h.call('nearest', {'target': 'detection:det-1'}).value['ranking'][0]['robot_id'], 'uav-001')

    def test_proposals_never_execute(self):
        for name, args in [('scout_area', {'robot_id': 'uav-001', 'area': AREA}),
                           ('go_to', {'robot_id': 'qd-001', 'target': 'detection:det-1'}),
                           ('hold', {'robot_id': 'qd-001'}), ('return_home', {'robot_id': 'ugv-001'}),
                           ('survey_area', {'robot_id': 'ugv-001', 'area': AREA})]:
            c = self.h.call(name, args, reason='why', after=['p0'])
            self.assertEqual((c.ok, c.kind), (True, 'proposal'), name)
            self.assertEqual((c.value['tool'], c.value['robot_id'], c.value['reason'], c.value['after']), (name, args['robot_id'], 'why', ['p0']))
        self.assertEqual(len(self.h.proposals), 5)
        self.assertEqual([t['permission'] for t in self.h.trace], ['PROPOSE'] * 5)

    def test_stop_is_immediate(self):
        c = self.h.call('stop', {})
        self.assertEqual((c.kind, c.value['robot_id'], c.value['tool']), ('stop', 'all', 'stop'))
        self.assertEqual(self.h.call('stop', {'robot_id': 'qd-001'}).value['robot_id'], 'qd-001')
        self.assertEqual(self.h.call('stop', {'robot_id': 'ghost'}).code, 'unknown_robot')

    def test_schema_validation(self):
        for name, args in [('go_to', {'robot_id': 'qd-001'}), ('go_to', {'robot_id': 1, 'target': 'x'}),
                           ('hold', {'robot_id': 'qd-001', 'extra': 1}), ('scout_area', {'robot_id': 'uav-001', 'area': [[1, 2]]}),
                           ('scout_area', {'robot_id': 'uav-001', 'area': 'north'}), ('get_area', {'x': 1})]:
            self.assertEqual(self.h.call(name, args).code, 'bad_args', (name, args))
        self.assertEqual(self.h.call('launch_missiles', {}).code, 'unknown_tool')
        self.assertEqual(self.h.proposals, [])
        self.assertEqual(self.h.call('go_to', {'robot_id': 'qd-001', 'target': 'moon'}).code, 'bad_target')


class Hooks(unittest.TestCase):
    def code(self, name, args, rs=None, cfg=None):
        h, _ = harness(rs, cfg=cfg)
        c = h.call(name, args)
        return c.code if not c.ok else 'ok', h

    def test_robot_in_team(self):
        self.assertEqual(self.code('hold', {'robot_id': 'ghost'})[0], 'unknown_robot')

    def test_vehicle_type(self):
        self.assertEqual(self.code('scout_area', {'robot_id': 'ugv-001', 'area': AREA})[0], 'not_allowed')
        self.assertEqual(self.code('survey_area', {'robot_id': 'uav-001', 'area': AREA})[0], 'not_allowed')
        self.assertEqual(self.code('scout_area', {'robot_id': 'uav-001', 'area': AREA})[0], 'ok')

    def test_capability(self):
        rs = robots(**{'qd-001': dict(capabilities=['hold'])})
        self.assertEqual(self.code('go_to', {'robot_id': 'qd-001', 'target': 'point:10,106'}, rs)[0], 'no_capability')
        self.assertEqual(self.code('hold', {'robot_id': 'qd-001'}, rs)[0], 'ok')
        rs = robots(**{'qd-001': dict(capabilities=['hold', 'return_home', 'mission_start', 'mission_items'])})
        self.assertEqual(self.code('go_to', {'robot_id': 'qd-001', 'target': 'point:10,106'}, rs)[0], 'ok')
        rs = robots(**{'uav-001': dict(capabilities=['hold', 'mission_start', 'mission_items'])})  # backend vocabulary
        self.assertEqual(self.code('scout_area', {'robot_id': 'uav-001', 'area': AREA}, rs)[0], 'ok')
        self.assertEqual(self.code('return_home', {'robot_id': 'uav-001'}, rs)[0], 'no_capability')
        rs = robots(**{'qd-001': dict(capabilities=[])})                               # none reported: not judged
        self.assertEqual(self.code('go_to', {'robot_id': 'qd-001', 'target': 'point:10,106'}, rs)[0], 'ok')

    def test_online(self):
        rs = robots(**{'qd-001': dict(online=False)})
        self.assertEqual(self.code('hold', {'robot_id': 'qd-001'}, rs)[0], 'offline')
        self.assertEqual(self.code('stop', {'robot_id': 'qd-001'}, rs)[0], 'ok')         # stop never waits for hooks

    def test_battery_only_blocks_motion(self):
        rs = robots(**{'qd-001': dict(battery_pct=20)})
        self.assertEqual(self.code('go_to', {'robot_id': 'qd-001', 'target': 'point:10,106'}, rs)[0], 'battery')
        self.assertEqual(self.code('hold', {'robot_id': 'qd-001'}, rs)[0], 'ok')
        self.assertEqual(self.code('return_home', {'robot_id': 'qd-001'}, rs)[0], 'ok')
        self.assertEqual(self.code('go_to', {'robot_id': 'qd-001', 'target': 'point:10,106'}, rs, Config(min_battery_pct=15))[0], 'ok')
        rs = robots(**{'qd-001': dict(battery_pct=None)})
        self.assertEqual(self.code('go_to', {'robot_id': 'qd-001', 'target': 'point:10,106'}, rs)[0], 'ok')

    def test_error_leaves_trace_not_proposal(self):
        _, h = self.code('hold', {'robot_id': 'ghost'})
        self.assertEqual(h.proposals, [])
        self.assertEqual(h.trace[0]['result']['error'], 'unknown_robot')


class Logging(unittest.TestCase):
    def test_jsonl(self):
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, 'log.jsonl')
            st = State(TEAM, dict(robots=robots()), AREA, Config(), 'en')
            h = Harness(st, log=p, session_id='s1')
            h.call('get_team', {})
            h.call('hold', {'robot_id': 'qd-001'})
            rows = [json.loads(x) for x in open(p)]
            self.assertEqual([(r['kind'], r['tool'], r['permission'], r['session']) for r in rows],
                             [('tool', 'get_team', 'READ', 's1'), ('tool', 'hold', 'PROPOSE', 's1')])
