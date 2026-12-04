"""Map agent: occupancy grid from UAV data, A* routes, rescue advance/follow and re-routing around new obstacles."""
import math
import time
import unittest

from orgcs_coordinator.planner.gridmap import BLOCKED, FREE, UNKNOWN, GridMap, parse_polygon
from tests.test_planner import goal, plan
from tests.v2_rig import AREA, DET, robots

LAT0, LON0 = 10.0, 106.0
DLAT = 1 / 111320.0
DLON = 1 / (111320.0 * math.cos(math.radians(LAT0)))


def pt(east, north):
    return [LAT0 + north * DLAT, LON0 + east * DLON]


def rect(e0, n0, e1, n1):
    return [pt(e0, n0), pt(e1, n0), pt(e1, n1), pt(e0, n1)]


class Grid(unittest.TestCase):
    def setUp(self):
        self.g = GridMap(LAT0, LON0, 200.0)

    def test_straight_when_empty(self):
        path, m = self.g.astar(tuple(pt(-100, 0)), tuple(pt(100, 0)))
        self.assertEqual(len(path), 1)                    # string pulling leaves only the goal
        self.assertAlmostEqual(m, 200, delta=1)

    def test_goes_around_a_wall(self):
        self.g.add_obstacle('wall', rect(-5, -60, 5, 60))
        path, m = self.g.astar(tuple(pt(-100, 0)), tuple(pt(100, 0)))
        self.assertGreater(len(path), 1)
        self.assertGreater(m, 200)
        self.assertFalse(self.g.blocked_path([pt(-100, 0)] + path))
        self.assertTrue(self.g.blocked_path([pt(-100, 0), pt(100, 0)]))

    def test_known_free_shortcut_beats_unknown(self):
        # Two equal detours round a wall; the UAV has seen only the southern one.
        self.g.add_obstacle('wall', rect(-5, -40, 5, 40))
        for e in range(-100, 101, 10):
            self.g.observe(*pt(e, -50), 15)
        path, _ = self.g.astar(tuple(pt(-60, 0)), tuple(pt(60, 0)))
        self.assertTrue(all(p[0] <= LAT0 for p in path[:-1]), path)

    def test_observe_does_not_clear_obstacles(self):
        self.g.add_obstacle('box', rect(-10, -10, 10, 10))
        self.g.observe(LAT0, LON0, 50)
        c = self.g.ij(LAT0, LON0)
        self.assertEqual(self.g.at(*c), BLOCKED)
        self.assertEqual(self.g.at(*self.g.ij(*pt(30, 0))), FREE)
        self.assertEqual(self.g.at(*self.g.ij(*pt(150, 150))), UNKNOWN)

    def test_goal_inside_obstacle_and_off_map(self):
        self.g.add_obstacle('box', rect(-10, -10, 10, 10))
        start = pt(-100, 0)
        res = self.g.astar(tuple(start), (LAT0, LON0))
        self.assertIsNotNone(res)                         # stops at the nearest open cell, not inside the obstacle
        self.assertFalse(self.g.blocked_path([start] + res[0]))
        self.assertNotEqual(self.g.at(*self.g.ij(*res[0][-1])), BLOCKED)
        self.assertIsNone(self.g.astar(tuple(pt(-100, 0)), tuple(pt(900, 0))))

    def test_no_route(self):
        self.g.add_obstacle('ring', rect(-30, -30, 30, 30))
        self.g.cells = bytearray(b if b == BLOCKED else UNKNOWN for b in self.g.cells)
        inner = GridMap(LAT0, LON0, 200.0)
        for oid, r in (('n', rect(-40, 30, 40, 40)), ('s', rect(-40, -40, 40, -30)),
                       ('w', rect(-40, -40, -30, 40)), ('e', rect(30, -40, 40, 40))):
            inner.add_obstacle(oid, r)
        self.assertIsNone(inner.astar((LAT0, LON0), tuple(pt(150, 0))))

    def test_parse_polygon(self):
        self.assertEqual(parse_polygon('1,2;3,4;5,6'), [[1, 2], [3, 4], [5, 6]])
        for bad in ('', '1,2;3,4', 'a,b;c,d;e,f', '91,0;0,0;0,1', None):
            self.assertIsNone(parse_polygon(bad))

    def test_public_round_trip(self):
        self.g.add_obstacle('box', rect(-10, -10, 10, 10))
        p = self.g.public()
        self.assertEqual(p['rows'] * p['cols'], len(self.g.cells))
        self.assertLess(p['south'], LAT0)
        self.assertGreater(p['north'], LAT0)
        self.assertEqual(p['obstacles'][0]['id'], 'box')

    def test_speed_full_size(self):
        g = GridMap.around(AREA)
        t = time.perf_counter()
        self.assertIsNotNone(g.astar(tuple(AREA[0]), tuple(AREA[2])))
        self.assertLess(time.perf_counter() - t, 2.0)


def with_map(*a, **kw):
    sess, st, h, pl = plan(*a, **kw)
    sess.map = GridMap.around(AREA)
    return sess, st, h, pl


class Rescue(unittest.TestCase):
    def test_uav_scouts_ugv_leads_quadrupeds_follow(self):
        sess, st, h, pl = with_map(dets=())
        g = goal(sess, 'rescue', args=dict(area=AREA))
        self.assertEqual(pl.pursue(g)[0], 'call')
        by = {p['robot_id']: p for p in h.proposals}
        self.assertEqual(by['uav-001']['tool'], 'scout_area')
        lead = by['ugv-001']
        self.assertEqual(lead['tool'], 'go_to')
        self.assertIn('path', lead['args'])
        for q in ('qd-001', 'qd-002'):
            self.assertEqual(by[q]['after'], [lead['id']])
            self.assertEqual(by[q]['args']['path'][-len(lead['args']['path']):], lead['args']['path'])

    def test_detection_preempts_advance_with_a_star_routes(self):
        sess, st, h, pl = with_map(dets=())
        pl.pursue(goal(sess, 'rescue', args=dict(area=AREA)))
        advance = {p['id'] for p in h.proposals if p['tool'] == 'go_to'}
        st.detections = [DET]
        del h.proposals[:]
        pl.on_event(dict(code='detection.found', robot_id='uav-001', attributes={'id': 'det-1'}))
        gos = [p for p in h.proposals if p['tool'] == 'go_to']
        self.assertEqual({p['robot_id'] for p in gos}, {'qd-001', 'ugv-001'} | ({'qd-002'} & {p['robot_id'] for p in gos}))
        self.assertTrue(all(p['args']['target'] == 'detection:det-1' and p['args']['path'] for p in gos))
        self.assertTrue(advance & set(pl.superseded))

    def test_obstacle_on_route_reroutes(self):
        sess, st, h, pl = with_map(dets=[DET])
        pl.pursue(goal(sess, 'respond', args=dict(target=dict(id='det-1', lat=DET['lat'], lon=DET['lon']))))
        old = next(p for p in h.proposals if p['robot_id'] == 'qd-001')
        r = next(x for x in robots() if x['robot_id'] == 'qd-001')
        a, b = (r['lat'], r['lon']), (DET['lat'], DET['lon'])
        mid = ((a[0] + b[0]) / 2, (a[1] + b[1]) / 2)
        box = '%f,%f;%f,%f;%f,%f;%f,%f' % (mid[0] - 3e-4, mid[1] - 3e-4, mid[0] - 3e-4, mid[1] + 3e-4,
                                           mid[0] + 3e-4, mid[1] + 3e-4, mid[0] + 3e-4, mid[1] - 3e-4)
        del h.proposals[:]
        out, msg = pl.on_event(dict(code='obstacle.found', robot_id='uav-001', attributes={'obstacle_id': 'b1', 'polygon': box}))
        self.assertIn(old['id'], pl.superseded)
        new = next(p for p in h.proposals if p['robot_id'] == 'qd-001')
        self.assertFalse(sess.map.blocked_path([[r['lat'], r['lon']]] + new['args']['path']))
        self.assertGreater(new['args']['path_m'], old['args']['path_m'])
        self.assertIn('b1', msg)

    def test_map_tick_is_quiet(self):
        sess, st, h, pl = with_map(dets=())
        self.assertEqual(pl.on_event(dict(code='map.tick', robot_id='', attributes={})), ('info', ''))


if __name__ == '__main__':
    unittest.main()


class Shadow(unittest.TestCase):
    def test_ground_team_trails_the_flying_uav_in_explore(self):
        sess, st, h, pl = with_map(dets=())
        pl.pursue(goal(sess, 'rescue', args=dict(area=AREA, auto=True, half_m=200)))
        self.assertEqual({p['tool'] for p in h.proposals}, {'scout_area'})     # ground team waits at first
        uav = st.robots['uav-001']
        uav.update(mission_state='active', lat=10.003, lon=106.003)
        del h.proposals[:]
        pl.on_event(dict(code='map.tick', robot_id='', attributes={}))
        first = {p['robot_id']: p for p in h.proposals}
        self.assertEqual(set(first), {'ugv-001', 'qd-001', 'qd-002'})
        self.assertTrue(all(p['tool'] == 'go_to' and p['args']['path'] for p in first.values()))
        self.assertEqual(first['qd-001']['after'], [first['ugv-001']['id']])     # quadrupeds follow the UGV
        del h.proposals[:]
        pl.on_event(dict(code='map.tick', robot_id='', attributes={}))
        self.assertEqual(h.proposals, [])                                      # UAV has not moved far enough
        uav.update(lat=10.004)                                                 # ~110 m further
        pl.on_event(dict(code='map.tick', robot_id='', attributes={}))
        self.assertEqual(len(h.proposals), 3)
        self.assertTrue({p['id'] for p in first.values()} <= set(pl.superseded))

    def test_no_trailing_once_a_target_is_handled_or_area_drawn(self):
        sess, st, h, pl = with_map(dets=[DET])
        pl.pursue(goal(sess, 'rescue', args=dict(area=AREA, auto=True, half_m=200)))
        st.robots['uav-001'].update(mission_state='active', lat=10.003, lon=106.003)
        n = len(h.proposals)
        pl.on_event(dict(code='map.tick', robot_id='', attributes={}))
        self.assertEqual(len(h.proposals), n)
