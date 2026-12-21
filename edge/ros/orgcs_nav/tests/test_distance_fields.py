"""Independent geometry and latency regressions for cached collision checking."""
from concurrent.futures import Future
import math
import threading
import time
import unittest

import numpy as np

from core.grid import Frame, Grid, Pose, advance
from core.navigation import Navigator
from core.planner import _connections, plan
from core.frontier import select_frontiers
from sim import Sensor, fixtures, task
from tests.test_navigation import feed, independent_body_clear, ready, room
from tests.test_synthetic_room import room as synthetic_room


class DistanceFieldTests(unittest.TestCase):
    def test_distance_to_full_squares_including_empty_fields(self):
        cells = np.ones((9, 11), np.uint8)
        cells[2, 3], cells[6, 8] = 2, 0
        for cells in (cells, np.ones_like(cells), np.full_like(cells, 2)):
            grid = Grid(cells, .13, -.4, .2)
            self.assertFalse(grid.cells.flags.writeable)
            self.assertFalse(grid.occupied_distance.flags.writeable)
            for field, mask in ((grid.occupied_distance, cells == 2),
                                (grid.blocked_distance, cells != 1)):
                for j, i in ((0, 0), (5, 7), (18, 22), (4, 6)):
                    x, y = i*grid.field_res, j*grid.field_res
                    expected = 2.0
                    for b, a in zip(*np.nonzero(mask)):
                        dx = max(a*grid.res-x, 0, x-(a+1)*grid.res)
                        dy = max(b*grid.res-y, 0, y-(b+1)*grid.res)
                        expected = min(expected, math.hypot(dx, dy))
                    self.assertAlmostEqual(math.sqrt(field[j, i]), expected, places=10)

    def test_every_accepted_pose_passes_independent_rectangle_oracle(self):
        rng = np.random.default_rng(20261205)
        maps = fixtures()+[("synthetic", synthetic_room(), Pose(2, 4, 0))]
        for name, truth, start in maps:
            for grid in (truth, Sensor(truth).scan(start)):
                n = 3000
                x = rng.uniform(grid.ox-.1, grid.ox+grid.w*grid.res+.1, n)
                y = rng.uniform(grid.oy-.1, grid.oy+grid.h*grid.res+.1, n)
                yaw = rng.uniform(-math.pi, math.pi, n)
                clearance = rng.choice([0, .05, .1, .25, .35], n)
                guard = rng.choice([0, .015, .021], n)
                unknown = rng.integers(0, 2, n).astype(bool)
                # Guard can vary in these calls only by grouping; it is a
                # scalar motion bound in the production swept-path interface.
                accepted = np.zeros(n, bool)
                for g in np.unique(guard):
                    mask = guard == g
                    accepted[mask] = grid.check_many(x[mask], y[mask], yaw[mask], clearance[mask],
                                                     unknown[mask], float(g)) >= 0
                self.assertGreater(np.count_nonzero(accepted), 0, name)
                for i in np.flatnonzero(accepted):
                    self.assertTrue(independent_body_clear(grid, x[i], y[i], yaw[i],
                                                           clearance[i]+guard[i], bool(unknown[i])),
                                    (name, x[i], y[i], yaw[i], clearance[i], guard[i], unknown[i]))
                for i in range(100):
                    self.assertEqual(grid.check(Pose(x[i], y[i], yaw[i]), clearance[i], bool(unknown[i]),
                                                float(guard[i])) >= 0, accepted[i])

    def test_analytic_connections_reach_goal_with_bounded_curvature(self):
        rng = np.random.default_rng(31)
        for _ in range(100):
            pose = Pose(*rng.uniform(-3, 3, 3))
            goal = tuple(rng.uniform(-3, 3, 2))
            for segments in _connections(pose, goal):
                q = pose
                for segment in segments:
                    self.assertGreater(segment.length, 0)
                    self.assertLessEqual(abs(segment.curvature), 1/.9+1e-9)
                    q = advance(q, segment.curvature, segment.length)
                self.assertLess(math.dist(q.xy(), goal), 1e-7)

    def test_replanning_does_not_restart_parked_clearance_allowance(self):
        grid = room()
        cells = grid.cells.copy()
        for j in range(grid.h):
            if abs(grid.center(0, j)[1]) >= .55:
                cells[j, :] = 2
        grid = Grid(cells, grid.res, grid.ox, grid.oy)
        pose = Pose(0, 0, 0)
        first = plan(grid, pose, (.3, 0), .05)
        continued = plan(grid, pose, (.3, 0), .05, parked_offset=.3)
        self.assertEqual(first.clearance, .35)
        self.assertEqual(continued.clearance, .25)
        self.assertEqual(continued.parked_offset, .3)


class WorkerTests(unittest.TestCase):
    def test_default_worker_never_waits_for_planner_and_stop_discards_running_result(self):
        entered, release = threading.Event(), threading.Event()
        grid, pose = room(), Pose(0, 0, 0)
        def blocked(*args, **kwargs):
            entered.set()
            if not release.wait(2):
                raise AssertionError("test did not release planner")
            return plan(*args, **kwargs)
        nav = Navigator(explore_mode="guided", carrot=False, planner=blocked)
        try:
            nav.update_pose(pose, 0)
            nav.update_map(Frame(1, pose, grid), 0)
            nav.receive(task("goto", goal={"x": 2, "y": 0, "tol_m": .2}), 0, 0)
            durations = []
            for i in range(200):
                began = time.perf_counter()
                self.assertFalse(nav.tick(0, 0).valid)
                durations.append((time.perf_counter()-began)*1000)
            self.assertTrue(entered.wait(1))
            self.assertLess(np.percentile(durations, 99), 5)
            nav.receive({"v": 1, "type": "stop"}, 0, 0)
            release.set()
            self.assertFalse(nav.tick(0, 0).valid)
            self.assertIsNone(nav.planning)
            self.assertIsNone(nav.path)
        finally:
            release.set()
            nav.close()

    def test_failed_refresh_keeps_path_and_map_invalidation_discards_running_result(self):
        class Executor:
            def submit(self, fn, *args):
                self.future, self.fn, self.args = Future(), fn, args
                return self.future
        executor = Executor()
        nav, grid = ready(executor=executor)
        self.assertFalse(feed(nav, grid, nav.pose, 0).valid)
        executor.future.set_result(executor.fn(*executor.args))
        self.assertTrue(feed(nav, grid, nav.pose, .05).valid)
        self.assertTrue(feed(nav, grid, nav.pose, 1.1).valid)
        executor.future.set_result((None, nav.goal, False))
        self.assertTrue(feed(nav, grid, nav.pose, 1.15).valid)
        self.assertEqual(nav.recoveries, 0)
        self.assertTrue(feed(nav, grid, nav.pose, 2.2).valid)
        obsolete = executor.future
        obsolete.set_running_or_notify_cancel()
        cells = grid.cells.copy()
        i, j = grid.cell(.8, 0)
        cells[j-8:j+8, i:i+2] = 2
        changed = Grid(cells, grid.res, grid.ox, grid.oy)
        self.assertFalse(feed(nav, changed, nav.pose, 2.25).valid)
        obsolete.set_result((None, (99, 99), False))
        self.assertFalse(feed(nav, changed, nav.pose, 2.3).valid)
        self.assertIsNone(nav.path)
        nav.close()

    def test_active_follower_latency_with_real_planning_worker(self):
        maps = fixtures()+[("synthetic", synthetic_room(), Pose(2, 4, 0))]
        for name, truth, pose in maps:
            grid = Sensor(truth).scan(pose)
            candidate = select_frontiers(grid, pose, pose, [pose.xy()])[0]
            nav = Navigator(explore_mode="guided", carrot=False, )
            durations = []
            try:
                nav.update_pose(pose, 0)
                nav.update_map(Frame(1, pose, grid), 0)
                nav.receive(task("explore"), 0, 0)
                nav.path = plan(grid, pose, candidate.xy, .25, max_expansions=500)
                self.assertIsNotNone(nav.path, name)
                nav.goal = candidate.xy
                nav.follower.join(nav.path, pose)
                nav.state = "driving"
                for _ in range(150):
                    # Stress map validation and replanning while the follower
                    # remains active. A short yield lets real worker CPU run.
                    nav.map_dirty, nav.last_plan = True, -math.inf
                    began = time.perf_counter()
                    command = nav.tick(0, 0)
                    durations.append((time.perf_counter()-began)*1000)
                    self.assertTrue(command.valid, name)
                    time.sleep(.002)
                p99 = float(np.percentile(durations, 99))
                print(f"WORKER {name} active tick p99={p99:.3f} ms", flush=True)
                self.assertLess(p99, 5, name)
            finally:
                nav.close()


if __name__ == "__main__":
    unittest.main()
