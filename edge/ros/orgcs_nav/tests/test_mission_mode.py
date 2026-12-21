"""Mission mode only decides waypoints; it cannot grant steering authority."""
import math
import unittest
import numpy as np
from core.contract import decode, encode
from core.grid import Frame, Grid, Pose
from core.navigation import Navigator
from sim import task
from tests.test_navigation import feed, room


def ready(grid=None, **kwargs):
    nav = Navigator(synchronous=True, **kwargs)
    grid = grid or room(240)
    nav.update_pose(Pose(0, 0, 0), 0)
    nav.update_map(Frame(1, nav.pose, grid), 0)
    nav.receive(task("explore"), 0, 0)
    return nav, grid


class MissionModeTests(unittest.TestCase):
    def test_corridor_rolling_extension_and_no_steering(self):
        nav, grid = ready()
        self.assertEqual(nav.explore_mode, "mission")
        self.assertFalse(feed(nav, grid, nav.pose, 0).valid)
        self.assertEqual(nav.mission["waypoints"], [{"x": x, "y": 0.0} for x in (2, 4, 6, 8, 10)])
        initial = nav.mission["seq"]
        self.assertEqual(decode(encode(nav.mission)), nav.mission)
        for i in range(1, 17):
            self.assertFalse(feed(nav, grid, Pose(i*.5, 0, 0), i).valid)
        self.assertGreater(nav.mission["seq"], initial)
        self.assertEqual(nav.state, "driving")
        self.assertIsNone(nav.request)

    def test_corridor_few_uploads_and_chain_bounds(self):
        nav, grid = ready(Grid(np.ones((100, 600), np.uint8), 0.1, -5.0, -5.0))  # 60 m long, 10 m wide
        feed(nav, grid, nav.pose, 0)
        pts = nav.mission["waypoints"]
        self.assertEqual(len(pts), 5)
        self.assertTrue(all(math.hypot(p["x"], p["y"]) <= 10.0 for p in pts))
        first, seqs = nav.mission_seq, set()
        for i in range(1, 51):  # 20 m at 0.8 m/s, decisions every 0.5 s
            feed(nav, grid, Pose(i*.4, 0, 0), i*.5)
            seqs.add(nav.mission_seq)
            pose = Pose(i*.4, 0, 0)
            self.assertTrue(all(math.hypot(p["x"]-pose.x, p["y"]) <= 10.0 for p in nav.mission["waypoints"]))
        self.assertLessEqual(nav.mission_seq - first, 3)

    def test_speckle_toggle_on_ray_does_not_upload(self):
        nav, grid = ready()
        feed(nav, grid, nav.pose, 0)
        seq = nav.mission_seq
        for i in range(1, 9):
            cells = grid.cells.copy()
            if i % 2:
                cells[grid.cell(0, 0)[1], grid.cell(1.5, 0)[0]] = 2
            feed(nav, Grid(cells, grid.res, grid.ox, grid.oy), nav.pose, i*.5)
        self.assertEqual(nav.mission_seq, seq)

    def test_block_within_one_meter_replans_at_once(self):
        nav, grid = ready(Grid(np.ones((100, 600), np.uint8), 0.1, -5.0, -5.0))
        feed(nav, grid, nav.pose, 0)
        seq = nav.mission_seq
        cells = grid.cells.copy()
        j, i = grid.cell(0, 0)[1], grid.cell(0.9, 0)[0]
        cells[j-1:j+2, i:i+2] = 2  # a post 0.9 m ahead on the ray
        feed(nav, Grid(cells, grid.res, grid.ox, grid.oy), nav.pose, 1)
        self.assertGreater(nav.mission_seq, seq)

    def _run_at(self, v, steps=6):
        nav, grid = ready(Grid(np.ones((100, 600), np.uint8), 0.1, -5.0, -5.0))
        for i in range(steps+1):
            feed(nav, grid, Pose(i*.5*v, 0, 0), i*.5)
        return nav, grid, Pose(steps*.5*v, 0, 0), steps*.5

    def _block_at(self, v, ahead, steps=6):
        nav, grid, pose, t = self._run_at(v, steps)
        seq = nav.mission_seq
        pose = Pose(pose.x+.5*v, 0, 0)  # still moving at v when the block shows up
        cells = grid.cells.copy()
        j, i = grid.cell(pose.x, 0)[1], grid.cell(pose.x+ahead, 0)[0]
        cells[j-1:j+2, i:i+2] = 2
        blocked = Grid(cells, grid.res, grid.ox, grid.oy)
        feed(nav, blocked, pose, t+.5)
        return nav, seq

    def test_speed_is_measured(self):
        self.assertAlmostEqual(self._run_at(0.8)[0].speed, 0.8, delta=0.1)
        self.assertAlmostEqual(self._run_at(0.25)[0].speed, 0.25, delta=0.1)

    def test_block_1_8m_ahead_replans_at_once_at_0_8_mps(self):
        nav, seq = self._block_at(0.8, 1.8, 5)  # robot at x=2.0, next waypoint 4.0
        self.assertGreater(nav.mission_seq, seq)

    def test_block_1_8m_ahead_waits_at_0_25_mps(self):
        nav, seq = self._block_at(0.25, 1.1, 5)  # waypoint 2.0 is 1.4 m ahead; block beyond the 1.0 m near limit
        self.assertEqual(nav.mission_seq, seq)

    def test_debounce_at_0_8_mps_is_at_most_1_25_s(self):
        nav, grid, pose, t = self._run_at(0.8, 4)  # x=1.6, next waypoint 4.0
        seq = nav.mission_seq
        cells = grid.cells.copy()
        cells[grid.cell(0, 0)[1], grid.cell(3.8, 0)[0]] = 2  # on the ray, 2.2 m ahead: beyond the near limit
        blocked = Grid(cells, grid.res, grid.ox, grid.oy)
        feed(nav, blocked, pose, t)
        self.assertEqual(nav.mission_seq, seq)  # not immediate
        for k in range(1, 7):  # keeps moving 0.8 m/s
            feed(nav, blocked, Pose(pose.x+.2*k, 0, 0), t+.25*k)
            if nav.mission_seq > seq:
                break
        self.assertGreater(nav.mission_seq, seq)
        self.assertLessEqual(.25*k, 1.25)

    def test_waypoints_end_before_unknown_with_margin(self):
        grid = room(240)
        cells = grid.cells.copy()
        cells[:, grid.cell(7, 0)[0]:] = 0
        nav, grid = ready(Grid(cells, grid.res, grid.ox, grid.oy))
        feed(nav, grid, nav.pose, 0)
        self.assertEqual([p["x"] for p in nav.mission["waypoints"]], [2, 4, 6])

    def _unknown_after(self, free, wall=None, outdoor=True):
        grid = room(240)
        cells = grid.cells.copy()
        cells[:, grid.cell(free, 0)[0]:] = 0
        if wall:
            cells[:, grid.cell(wall, 0)[0]:grid.cell(wall, 0)[0]+3] = 2
        nav = Navigator(synchronous=True)
        grid = Grid(cells, grid.res, grid.ox, grid.oy)
        nav.update_pose(Pose(0, 0, 0), 0)
        nav.update_map(Frame(1, nav.pose, grid), 0)
        nav.receive(task("explore", **({"outdoor": True} if outdoor else {})), 0, 0)
        feed(nav, grid, nav.pose, 0)
        return [p["x"] for p in nav.mission["waypoints"]]

    def test_outdoor_chain_extends_through_unknown(self):
        self.assertEqual(self._unknown_after(3.0), [2, 4, 6, 8, 10])

    def test_indoor_chain_stops_at_unknown(self):
        self.assertEqual(self._unknown_after(3.0, outdoor=False), [2])

    def test_outdoor_chain_stops_before_obstacle_in_unknown(self):
        self.assertEqual(self._unknown_after(3.0, wall=7.0), [2, 4, 6])

    def _outdoor_drive(self, outdoor, steps=6):
        grid = room(240)
        cells = grid.cells.copy()
        cells[:, grid.cell(3.0, 0)[0]:] = 0
        grid = Grid(cells, grid.res, grid.ox, grid.oy)
        nav = Navigator(synchronous=True)
        nav.update_pose(Pose(0, 0, 0), 0)
        nav.update_map(Frame(1, nav.pose, grid), 0)
        nav.receive(task("explore", **({"outdoor": True} if outdoor else {})), 0, 0)
        feed(nav, grid, nav.pose, 0)
        seq = nav.mission_seq
        for i in range(1, steps+1):  # 0.5 m/s, past point 1 into the unknown stretch
            feed(nav, grid, Pose(i*.25, 0, 0), i*.5)
        return nav, grid, seq

    def test_outdoor_chain_in_unknown_is_clear_and_not_reuploaded(self):
        nav, grid, seq = self._outdoor_drive(True)
        self.assertTrue(nav._mission_clear())
        self.assertEqual(nav.mission_seq, seq)

    def test_outdoor_obstacle_on_chain_replans(self):
        nav, grid, seq = self._outdoor_drive(True)
        cells = grid.cells.copy()
        j, i = grid.cell(0, 0)[1], grid.cell(3.5, 0)[0]
        cells[j-2:j+3, i:i+2] = 2
        blocked = Grid(cells, grid.res, grid.ox, grid.oy)
        for k in range(8):  # debounced: ~2 s at the measured 0.47 m/s
            feed(nav, blocked, Pose(1.5, 0, 0), 3.5+k*.5)
        self.assertGreater(nav.mission_seq, seq)

    def test_outdoor_flag_must_be_bool(self):
        decode(encode(task("explore", outdoor=True)))
        with self.assertRaises(ValueError):
            decode(encode(task("explore", outdoor=1)))

    def test_wall_ahead_selects_side_and_never_reverse_waypoints(self):
        grid = room(120)
        cells = grid.cells.copy()
        cells[:, grid.cell(1.5, 0)[0]:] = 2
        nav, grid = ready(Grid(cells, grid.res, grid.ox, grid.oy))
        feed(nav, grid, nav.pose, 0)
        self.assertIsNotNone(nav.mission)
        self.assertEqual(nav.carrot_mode, "side")
        points = nav.mission["waypoints"]
        self.assertGreater(abs(points[0]["y"]), 0.8)
        self.assertLessEqual(points[0]["x"], 1.2)
        self.assertTrue(all(abs(p["y"]) >= abs(points[0]["y"]) for p in points))

    def test_corner_turns_to_open_side_before_creeping_in(self):
        # ugv-202 2026-12-18: wall 1.9 m ahead, wall close on the left, open on the right.
        grid = room(120)
        yy, xx = np.indices(grid.cells.shape)
        x, y = grid.ox+(xx+.5)*grid.res, grid.oy+(yy+.5)*grid.res
        cells = np.where((x >= 1.9) | (y >= 0.7), 2, 1).astype(np.uint8)
        nav, grid = ready(Grid(cells, grid.res, grid.ox, grid.oy))
        feed(nav, grid, nav.pose, 0)
        self.assertEqual(nav.carrot_mode, "side")
        self.assertLess(nav.mission["waypoints"][0]["y"], -0.8)

    def test_decision_log_names_mode_and_free_rays(self):
        grid = room(120)
        yy, xx = np.indices(grid.cells.shape)
        x, y = grid.ox+(xx+.5)*grid.res, grid.oy+(yy+.5)*grid.res
        cells = np.where((x >= 1.9) | (y >= 0.7), 2, 1).astype(np.uint8)
        nav, grid = ready(Grid(cells, grid.res, grid.ox, grid.oy))
        self.assertIsNone(nav.decision_log())
        feed(nav, grid, nav.pose, 0)
        line = nav.decision_log()
        self.assertIn("mode=side", line)
        self.assertIn("free_left=0.", line)
        self.assertRegex(line, r"free_right=[3-9]")

    def _closed_after(self, free):
        grid = room(120)
        yy, xx = np.indices(grid.cells.shape)
        x, y = grid.ox+(xx+.5)*grid.res, grid.oy+(yy+.5)*grid.res
        cells = np.where((x < free) & (abs(y) < .6), 1, 2).astype(np.uint8)
        return ready(Grid(cells, grid.res, grid.ox, grid.oy))

    def test_short_step_when_two_meter_step_does_not_fit(self):
        for free, expected in ((1.6, 0.8), (1.9, 1.2)):
            nav, grid = self._closed_after(free)
            feed(nav, grid, nav.pose, 0)
            pts = nav.mission["waypoints"]
            self.assertEqual(len(pts), 1, free)
            self.assertAlmostEqual(pts[0]["x"], expected)
            seq = nav.mission_seq
            for i in range(1, 11):  # parked in front of the wall: stable, no reverse ask, no re-uploads
                feed(nav, grid, nav.pose, i*.5)
                self.assertIsNone(nav.request)
            self.assertEqual(nav.mission_seq, seq)

    def test_blocked_below_shortest_step_reverses_on_the_robot(self):
        nav, grid = self._closed_after(0.9)
        for t in (0, .9, 1.8, 2.7, 3.6):
            feed(nav, grid, nav.pose, t)
        self.assertIsNone(nav.request)
        self.assertEqual(nav.state, "reversing")

    def test_dead_end_reverses_on_the_robot_and_waits(self):
        grid = room(120)
        yy, xx = np.indices(grid.cells.shape)
        x, y = grid.ox+(xx+.5)*grid.res, grid.oy+(yy+.5)*grid.res
        cells = np.where((x < 0.9) & (abs(y) < .6), 1, 2).astype(np.uint8)
        nav, grid = ready(Grid(cells, grid.res, grid.ox, grid.oy))
        self.assertFalse(feed(nav, grid, nav.pose, 0).valid)
        # Blocked: first wait 3 s for a passing person/robot, rechecking every 0.8 s.
        for t in (0.9, 1.8, 2.7):
            feed(nav, grid, nav.pose, t)
            self.assertIsNone(nav.request)
        feed(nav, grid, nav.pose, 3.6)
        self.assertIsNone(nav.request)
        self.assertIsNone(nav.mission)
        self.assertFalse(feed(nav, grid, nav.pose, 4.6).valid)
        self.assertEqual(nav.state, "reversing")

    def test_stuck_skips_straight_for_next_decision(self):
        nav, grid = ready()
        for i in range(8):
            feed(nav, grid, nav.pose, i)
        self.assertEqual(nav.carrot_mode, "side")
        self.assertEqual(nav.recoveries, 1)
        self.assertFalse(nav.command.valid)

    def test_stop_stale_grace_and_continue_keep_home(self):
        nav, grid = ready()
        feed(nav, grid, nav.pose, 0)
        home = nav.home
        kept = nav.mission
        nav.tick(.6, 600)
        self.assertIs(nav.mission, kept)  # brief gap: PX4 keeps its waypoints (no hold)
        self.assertNotEqual(nav.state, "stalled")
        self.assertIsNone(nav.request)
        nav.tick(2.7, 2700)
        self.assertEqual(nav.request["kind"], "error")
        feed(nav, grid, nav.pose, 2.8)
        self.assertIsNotNone(nav.mission)
        nav.receive({"v": 1, "type": "stop"}, 2.9, 2900)
        self.assertFalse(any(m["type"] == "mission" for m in nav.messages(3, 3000)))
        nav.update_pose(Pose(.4, 0, 0), 3)
        nav.receive(task("explore", 3), 3, 3000)
        self.assertEqual(nav.home, home)

    def test_link_loss_returns_via_trail_and_holds_at_home(self):
        nav, grid = ready(link_loss_s=2)
        for i in range(4):
            feed(nav, grid, Pose(i, 0, 0), i)
        feed(nav, grid, Pose(3, 0, 0), 6, heartbeat=False)
        self.assertTrue(nav.link_return)
        self.assertEqual(nav.mission["waypoints"][-1], {"x": 0, "y": 0})
        self.assertLess(nav.mission["waypoints"][0]["x"], 3)
        self.assertFalse(feed(nav, grid, Pose(0, 0, math.pi), 7, heartbeat=False).valid)
        self.assertEqual(nav.state, "holding")
        self.assertIsNone(nav.mission)

    def test_map_wall_changes_decision_and_replaces_mission(self):
        nav, grid = ready()
        feed(nav, grid, nav.pose, 0)
        seq = nav.mission["seq"]
        cells = grid.cells.copy()
        cells[:, grid.cell(1.5, 0)[0]:] = 2
        changed = Grid(cells, grid.res, grid.ox, grid.oy)
        self.assertFalse(feed(nav, changed, nav.pose, 1).valid)
        self.assertEqual(nav.mission_seq, seq)  # a wall 1.5 m out must persist 1.6 s before re-planning
        self.assertFalse(feed(nav, changed, nav.pose, 2.7).valid)
        self.assertEqual(nav.carrot_mode, "side")
        self.assertGreater(nav.mission["seq"], seq)

    def test_mission_retries_keep_sequence_until_extension(self):
        nav, grid = ready()
        feed(nav, grid, nav.pose, 0)
        first = [m for m in nav.messages(0, 1) if m["type"] == "mission"][0]
        self.assertFalse(any(m["type"] == "mission" for m in nav.messages(.5, 500)))
        second = [m for m in nav.messages(1, 1000) if m["type"] == "mission"][0]
        self.assertEqual(first["seq"], second["seq"])
        self.assertGreater([m for m in nav.messages(2, 2000) if m["type"] == "progress"][0]["dist_left_m"], 0)

    def test_goal_uses_px4_acceptance_radius(self):
        nav, grid = ready()
        nav.receive(task("goto", goal={"x": .45, "y": 0, "tol_m": .4}), 0, 0)
        self.assertFalse(feed(nav, grid, nav.pose, 0).valid)
        self.assertEqual(nav.state, "holding")
        self.assertEqual(nav.request["kind"], "done")
