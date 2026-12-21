"""New mission tools and team skills: takeoff, land, pause/resume, orbit, spiral_search, patrol, deliver, triage, perimeter."""
import math
import unittest

from orgcs_coordinator.harness.patterns import M_PER_DEG, orbit, spiral, split_ring
from orgcs_coordinator.team.build import build
from orgcs_coordinator.team.model import Ctx, Robot
from orgcs_coordinator.team.parser import Intent
from orgcs_coordinator.teamskills import run as skill
from tests.v2_rig import AREA, DET, TEAM, harness, robot, robots

CTX = Ctx([Robot(r['robot_id'], r['vehicle_type'], r['role']) for r in TEAM], [DET], AREA, 'en')


def m(a, b):
    return math.hypot((a[0] - b[0]) * M_PER_DEG, (a[1] - b[1]) * M_PER_DEG * math.cos(math.radians(a[0])))


class Patterns(unittest.TestCase):
    def test_orbit_is_a_closed_circle_at_the_radius(self):
        p = orbit(10.0, 106.0, 15.0)
        self.assertEqual(p[0], p[-1])
        self.assertTrue(all(abs(m(q, (10.0, 106.0)) - 15.0) < .05 for q in p))

    def test_spiral_starts_at_the_point_and_grows_to_the_radius(self):
        p = spiral(10.0, 106.0, 40.0, 8.0)
        self.assertLess(m(p[0], (10.0, 106.0)), .01)
        far = max(m(q, (10.0, 106.0)) for q in p)
        self.assertTrue(30 <= far <= 80, far)

    def test_split_ring_covers_every_boundary_vertex(self):
        parts = split_ring(AREA, 2)
        self.assertEqual(len(parts), 2)
        self.assertEqual({tuple(p) for s in parts for p in s}, {tuple(p) for p in AREA})


class Build(unittest.TestCase):
    def tools(self, name, robot=''):
        r = build(Intent(name, 'tool', robot, 'det-1'), CTX)
        return r.outcome, [(t['tool'], t['robot_id']) for t in r.tasks]

    def test_takeoff_and_land_default_to_the_uav(self):
        self.assertEqual(self.tools('takeoff'), ('call', [('takeoff', 'uav-001')]))
        self.assertEqual(self.tools('land'), ('call', [('land', 'uav-001')]))

    def test_takeoff_refuses_a_ground_robot(self):
        self.assertEqual(self.tools('takeoff', 'ugv-001')[0], 'refuse')

    def test_deliver_picks_the_supply_robot_and_orbit_the_scout(self):
        self.assertEqual(self.tools('deliver'), ('call', [('deliver', 'ugv-001')]))
        self.assertEqual(self.tools('orbit'), ('call', [('orbit', 'uav-001')]))
        self.assertEqual(self.tools('spiral_search'), ('call', [('spiral_search', 'uav-001')]))

    def test_pause_resume_and_patrol_for_the_whole_team(self):
        self.assertEqual(len(self.tools('pause_mission', 'all robots')[1]), 4)
        self.assertEqual(self.tools('resume_mission', 'ugv-001'), ('call', [('resume_mission', 'ugv-001')]))
        self.assertEqual(len(self.tools('patrol', 'all robots')[1]), 4)


class Harness(unittest.TestCase):
    def test_mission_tools_compute_paths(self):
        h, _ = harness(dets=[DET])
        for name, extra in (('orbit', {}), ('spiral_search', {}), ('deliver', {})):
            rid = 'ugv-001' if name == 'deliver' else 'uav-001'
            c = h.call(name, dict(robot_id=rid, target='detection:det-1', **extra))
            self.assertTrue(c.ok, (name, c.code))
            self.assertTrue(c.value['args']['path'])
        c = h.call('patrol', dict(robot_id='qd-001', area=AREA))
        self.assertTrue(c.ok and len(c.value['args']['path']) == 2 * len(AREA) + 1)

    def test_resume_only_a_paused_mission(self):
        h, _ = harness(robots(**{'ugv-001': dict(mission_state='paused')}))
        self.assertTrue(h.call('resume_mission', dict(robot_id='ugv-001')).ok)
        self.assertEqual(h.call('resume_mission', dict(robot_id='qd-001')).code, 'not_paused')

    def test_ground_robot_cannot_spiral_or_take_off(self):
        h, _ = harness()
        self.assertEqual(h.call('takeoff', dict(robot_id='ugv-001')).code, 'not_allowed')
        self.assertEqual(h.call('spiral_search', dict(robot_id='qd-001', target='point:10.0,106.0')).code, 'not_allowed')


class Skills(unittest.TestCase):
    def test_triage_one_nearest_robot_per_person(self):
        dets = [dict(DET, id='p1', lat=10.0011, lon=106.0), dict(DET, id='p2', lat=10.0019, lon=106.0)]
        h, st = harness(dets=dets)
        outcome, _ = skill('triage', st, h, 'en')
        pairs = {(p['robot_id'], p['args']['target']) for p in h.proposals}
        self.assertEqual(outcome, 'call')
        self.assertEqual(len(pairs), 2)
        self.assertEqual(len({r for r, _ in pairs}), 2)                  # never the same robot twice
        self.assertTrue(all(r != 'uav-001' for r, _ in pairs))            # ground robots only

    def test_triage_without_people_does_nothing(self):
        h, st = harness()
        self.assertEqual(skill('triage', st, h, 'en')[0], 'answer')
        self.assertEqual(h.proposals, [])

    def test_perimeter_gives_each_robot_its_own_stretch(self):
        h, st = harness()
        outcome, _ = skill('perimeter', st, h, 'en')
        self.assertEqual(outcome, 'call')
        self.assertEqual(len({p['robot_id'] for p in h.proposals}), len(AREA))
        self.assertTrue(all(p['tool'] == 'patrol' for p in h.proposals))


if __name__ == '__main__':
    unittest.main()


class Veto(unittest.TestCase):
    def test_takeoff_land_contradiction_is_asked_back(self):
        from orgcs_coordinator.planner.nlu_goals import _contradicts
        self.assertTrue(_contradicts('land', 'uav-001 rise and hover above us'))
        self.assertTrue(_contradicts('takeoff', 'drone come down'))
        self.assertFalse(_contradicts('land', 'uav-001 land'))
        self.assertFalse(_contradicts('takeoff', 'cat canh di'))
        self.assertFalse(_contradicts('land', 'land then take off again'))     # both words: the model decides
