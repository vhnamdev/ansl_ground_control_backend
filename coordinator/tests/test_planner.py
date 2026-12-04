import itertools
import random
import time
import unittest

from orgcs_coordinator.config import Config
from orgcs_coordinator.harness import Harness, State
from orgcs_coordinator.harness.geo import area_m2, split_strips
from orgcs_coordinator.planner.hungarian import hungarian
from orgcs_coordinator.planner.planner import Planner
from orgcs_coordinator.planner.session import Session
from tests.v2_rig import AREA, DET, TEAM, robot, robots


def plan(rs=None, dets=(DET,), cfg=None, team=TEAM, **gc):
    cfg = cfg or Config()
    sess = Session(team, AREA)
    st = State(team, dict(robots=rs if rs is not None else robots(), detections=list(dets)), AREA, cfg, 'en')
    h = Harness(st, sess)
    return sess, st, h, Planner(sess, h, st)


def goal(sess, name, **kw):
    return sess.goal(name, kw.pop('args', {}), kw)


class Hung(unittest.TestCase):
    def brute(self, c):
        n, m = len(c), len(c[0])
        if n <= m:
            return min(sum(c[i][p[i]] for i in range(n)) for p in itertools.permutations(range(m), n))
        return min(sum(c[p[j]][j] for j in range(m)) for p in itertools.permutations(range(n), m))

    def test_matches_brute_force(self):
        rng = random.Random(1)
        for _ in range(200):
            n, m = rng.randint(1, 5), rng.randint(1, 5)
            c = [[rng.randint(0, 20) for _ in range(m)] for _ in range(n)]
            pairs = hungarian(c)
            self.assertEqual(len(pairs), min(n, m))
            self.assertEqual(len({i for i, _ in pairs}), len(pairs))
            self.assertEqual(len({j for _, j in pairs}), len(pairs))
            self.assertEqual(sum(c[i][j] for i, j in pairs), self.brute(c), c)

    def test_known_and_empty(self):
        self.assertEqual(sorted(hungarian([[4, 1, 3], [2, 0, 5], [3, 2, 2]])), [(0, 1), (1, 0), (2, 2)])
        self.assertEqual(hungarian([]), [])
        self.assertEqual(hungarian([[3, 1]]), [(0, 1)])
        # greedy would give robot 0 -> target 0 (cost 1) then robot 1 -> target 1 (cost 100)
        self.assertEqual(sorted(hungarian([[1, 2], [2, 100]])), [(0, 1), (1, 0)])


class Geo(unittest.TestCase):
    def test_strips_cover_area(self):
        s = split_strips(AREA, 3)
        self.assertEqual(len(s), 3)
        self.assertAlmostEqual(sum(area_m2(x) for x in s), area_m2(AREA), delta=area_m2(AREA) * .01)
        tri = [[10.0, 106.0], [10.0, 106.03], [10.03, 106.03]]
        self.assertAlmostEqual(sum(area_m2(x) for x in split_strips(tri, 3)), area_m2(tri), delta=area_m2(tri) * .01)


class Search(unittest.TestCase):
    def test_best_uav_scouts(self):
        team = TEAM + [dict(robot_id='uav-002', vehicle_type='uav', role='')]
        rs = robots() + [robot('uav-002', 'uav', '', 10.0049, 106.0049)]      # next to the area centre
        sess, st, h, pl = plan(rs, team=team)
        pl.pursue(goal(sess, 'search', args=dict(area=AREA)))
        (p,) = h.proposals
        self.assertEqual((p['tool'], p['robot_id']), ('scout_area', 'uav-002'))
        self.assertIn('ETA', p['reason'])
        self.assertIn('80%', p['reason'])

    def test_ground_fallback_when_uav_battery_low(self):
        sess, st, h, pl = plan(robots(**{'uav-001': dict(battery_pct=25)}))
        out, text = pl.pursue(goal(sess, 'search', args=dict(area=AREA)))
        self.assertEqual(out, 'call')
        self.assertEqual({p['tool'] for p in h.proposals}, {'survey_area'})
        self.assertEqual(sorted(p['robot_id'] for p in h.proposals), ['qd-001', 'qd-002', 'ugv-001'])
        strips = [p['args']['area'] for p in h.proposals]
        self.assertAlmostEqual(sum(area_m2(s) for s in strips), area_m2(AREA), delta=area_m2(AREA) * .01)
        self.assertIn('battery below 30%', h.proposals[0]['reason'])
        self.assertIn('uav-001', h.proposals[0]['reason'])

    def test_nobody_available(self):
        rs = robots(**{'uav-001': dict(online=False), 'ugv-001': dict(online=False), 'qd-001': dict(online=False), 'qd-002': dict(online=False)})
        sess, st, h, pl = plan(rs)
        out, text = pl.pursue(goal(sess, 'search', args=dict(area=AREA)))
        self.assertEqual((out, h.proposals), ('refuse', []))
        self.assertIn('offline', text)

    def test_constraints(self):
        for c, want in [(dict(exclude=['uav-001']), 'survey_area'), (dict(only=['ugv']), 'survey_area'),
                        (dict(prefer=['uav']), 'scout_area'), (dict(only=['uav']), 'scout_area')]:
            sess, st, h, pl = plan()
            pl.pursue(sess.goal('search', dict(area=AREA), c))
            self.assertEqual({p['tool'] for p in h.proposals}, {want}, c)
        sess, st, h, pl = plan()
        pl.pursue(sess.goal('search', dict(area=AREA), dict(only=['ugv'])))
        self.assertEqual([p['robot_id'] for p in h.proposals], ['ugv-001'])


class Respond(unittest.TestCase):
    def t(self, i='det-1', lat=10.005, lon=106.005):
        return dict(id=i, lat=lat, lon=lon, label='person')

    def test_min_eta_approach_and_supply_after(self):
        sess, st, h, pl = plan()
        out, _ = pl.pursue(goal(sess, 'respond', args=dict(target=self.t())))
        by = {p['robot_id']: p for p in h.proposals}
        # qd-001 (641 m) is closer to the target than qd-002 (665 m); same cruise speed
        self.assertEqual(set(by), {'qd-001', 'ugv-001'})
        self.assertEqual(by['ugv-001']['after'], [by['qd-001']['id']])
        self.assertTrue(by['qd-001']['reason'].startswith('qd-001') and 'ETA' in by['qd-001']['reason'])
        self.assertEqual(by['ugv-001']['args']['target'], 'detection:det-1')

    def test_battery_online_exclude_prefer_only(self):
        def who(rs=None, **c):
            sess, st, h, pl = plan(rs)
            pl.pursue(sess.goal('respond', dict(target=self.t()), c))
            return {p['robot_id'] for p in h.proposals if p['robot_id'].startswith('qd')}
        self.assertEqual(who(), {'qd-001'})
        self.assertEqual(who(robots(**{'qd-001': dict(battery_pct=29)})), {'qd-002'})
        self.assertEqual(who(robots(**{'qd-001': dict(online=False)})), {'qd-002'})
        self.assertEqual(who(exclude=['qd-001']), {'qd-002'})
        self.assertEqual(who(exclude=['quadruped']), set())
        self.assertEqual(who(prefer=['qd-002']), {'qd-002'})
        self.assertEqual(who(only=['qd-002']), {'qd-002'})
        self.assertEqual(who(prefer=['qd-002'], exclude=['qd-002']), {'qd-001'})

    def test_no_robot_is_refused_with_reason(self):
        sess, st, h, pl = plan(robots(**{'qd-001': dict(online=False), 'qd-002': dict(online=False)}))
        out, text = pl.pursue(goal(sess, 'respond', args=dict(target=self.t())))
        self.assertEqual((out, h.proposals), ('refuse', []))      # the supply robot waits for an approach robot
        self.assertIn('No robot for', text)

    def test_two_targets_assigned_by_total_eta(self):
        # greedy per target would send qd-002 (closest to both) to the first target; the optimum splits them
        rs = robots(**{'qd-001': dict(lat=10.0, lon=106.0), 'qd-002': dict(lat=10.0, lon=106.0009)})
        a, b = self.t('a', 10.0, 106.001), self.t('b', 10.0, 106.0002)
        sess, st, h, pl = plan(rs, dets=[a, b])
        pl.respond(sess.goal('respond', {}, {}), [a, b], sess.node('g', 'goal'))
        by = {p['args']['target']: p['robot_id'] for p in h.proposals if p['robot_id'].startswith('qd')}
        self.assertEqual(by, {'detection:a': 'qd-002', 'detection:b': 'qd-001'})

    def test_unassigned_target_is_reported(self):
        ts = [self.t('a'), self.t('b', 10.01, 106.01)]
        sess, st, h, pl = plan(robots(**{'qd-002': dict(online=False)}), dets=ts)
        pl.respond(sess.goal('respond', {}, {}), ts, sess.node('g', 'goal'))
        self.assertEqual(len([p for p in h.proposals if p['robot_id'].startswith('qd')]), 1)
        self.assertTrue(any('No robot for' in n for n in pl.notes))
        self.assertIn('blocked', [n.status for n in sess.nodes.values()])

    def test_regroup_recall_hold(self):
        sess, st, h, pl = plan()
        pl.pursue(sess.goal('regroup', dict(point=[10.0, 106.0]), {}))
        self.assertEqual({p['robot_id'] for p in h.proposals}, {'ugv-001', 'qd-001', 'qd-002'})        # ground only
        sess, st, h, pl = plan(robots(**{'qd-001': dict(online=False)}))
        pl.pursue(sess.goal('recall', {}, dict(exclude=['uav'])))
        self.assertEqual({p['robot_id'] for p in h.proposals}, {'ugv-001', 'qd-002'})
        self.assertEqual({p['tool'] for p in h.proposals}, {'return_home'})
        sess, st, h, pl = plan()
        pl.pursue(goal(sess, 'hold_all'))
        self.assertEqual({p['tool'] for p in h.proposals}, {'hold'})
        self.assertEqual(len(h.proposals), 4)


class Replan(unittest.TestCase):
    def test_failed_mission_goes_to_next_best(self):
        sess, st, h, pl = plan()
        pl.pursue(goal(sess, 'respond', args=dict(target=dict(id='det-1', lat=10.005, lon=106.005, label='person'))))
        first = next(p for p in h.proposals if p['robot_id'].startswith('qd'))
        sess2, st2, h2, pl2 = sess, st, Harness(st, sess), None
        pl2 = Planner(sess, h2, st)
        pl2.on_event(dict(code='mission.failed', robot_id=first['robot_id'], attributes={}))
        new = [p for p in h2.proposals if p['tool'] == 'go_to' and p['robot_id'].startswith('qd')]
        self.assertEqual(len(new), 1)
        self.assertNotEqual(new[0]['robot_id'], first['robot_id'])
        self.assertIn(first['id'], pl2.superseded)
        self.assertIn('mission failed', new[0]['reason'])
        # the supply proposal was re-linked to the new approach proposal
        sup = [p for p in h2.proposals if p['robot_id'] == 'ugv-001']
        self.assertEqual(sup[0]['after'], [new[0]['id']])

    def test_completed_marks_done(self):
        sess, st, h, pl = plan()
        pl.pursue(goal(sess, 'respond', args=dict(target=dict(id='det-1', lat=10.005, lon=106.005, label='person'))))
        pl.on_event(dict(code='mission.completed', robot_id='qd-001', attributes={}))
        self.assertEqual(sess.proposals[h.proposals[0]['id']]['status'], 'done')

    def test_battery_below_threshold_reassigns(self):
        sess, st, h, pl = plan()
        pl.pursue(goal(sess, 'respond', args=dict(target=dict(id='det-1', lat=10.005, lon=106.005, label='person'))))
        st2 = State(TEAM, dict(robots=robots(**{'qd-001': dict(battery_pct=12)}), detections=[DET]), AREA, Config(), 'en')
        h2 = Harness(st2, sess)
        pl2 = Planner(sess, h2, st2)
        pl2.on_event(dict(code='battery.low', robot_id='qd-001', attributes={}))
        self.assertEqual([p['robot_id'] for p in h2.proposals if p['robot_id'].startswith('qd')], ['qd-002'])
        # nothing more to do on the next event: no churn
        h3 = Harness(st2, sess)
        pl3 = Planner(sess, h3, st2)
        pl3.on_event(dict(code='noop', robot_id='', attributes={}))
        self.assertEqual((h3.proposals, pl3.superseded), ([], []))


class Latency(unittest.TestCase):
    def test_10_robots_5_detections(self):
        team = [dict(robot_id=f'g-{i}', vehicle_type='quadruped' if i % 2 else 'ugv', role='approach' if i < 6 else 'supply') for i in range(10)]
        rs = [robot(t['robot_id'], t['vehicle_type'], t['role'], 10 + i * 1e-3, 106 + i * 1e-3) for i, t in enumerate(team)]
        dets = [dict(id=f'd{i}', lat=10.01 + i * 2e-3, lon=106.01, label='person') for i in range(5)]
        best = 1e9
        for _ in range(20):
            sess, st, h, pl = plan(rs, dets=dets, team=team)
            g = sess.goal('respond', {}, {})
            root = sess.node('g', 'goal')
            t0 = time.perf_counter()
            pl.respond(g, [dict(d) for d in dets], root)
            best = min(best, time.perf_counter() - t0)
        self.assertEqual(len(h.proposals), 5 + 4)          # 5 approach + 4 supply robots
        print('planner latency 10 robots / 5 detections: %.2f ms (best of 20)' % (best * 1e3))
        self.assertLess(best, .05)                         # budget is 10 ms; the assert is generous for loaded CI
