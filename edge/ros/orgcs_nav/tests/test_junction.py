"""Corridor topology, refreshed decisions and real bicycle/ray-cast episodes."""
from dataclasses import replace
import math
import time
import unittest
from unittest.mock import patch

import numpy as np

from core.contract import decode, encode
from core.grid import Frame, Grid, Pose, wrap
from core.junction import Branch, Junction, LOOKAHEAD, MIN_LENGTH, MIN_WIDTH, decide, detect_junction, in_branch
from core.navigation import Navigator
from core.planner import Segment, sweep
from sim import Bicycle, DeterministicExecutor, DT, Sensor, task
from tests.test_navigation import independent_body_clear, room


def corridors(kind="4-way", width=1.6, blocked=False):
    cells = np.full((140, 140), 2, np.uint8)
    yy, xx = np.indices(cells.shape)
    x, y = -7+(xx+0.5)*0.1, -7+(yy+0.5)*0.1
    horizontal = (abs(y) < width/2) & (x < (width/2 if kind == "T" else 6.8)) & (x > -6.8)
    cells[horizontal | ((abs(x) < width/2) & (abs(y) < 6.8))] = 1
    if blocked:
        cells[(x >= 0.9) & (x < 1.1) & (abs(y) < width/2)] = 2
    return Grid(cells, 0.1, -7, -7)


def mapped_sensor(truth, right_known=False):
    sensor = Sensor(truth)
    if right_known:
        for y in (-1.0, -3.5, -6.1):
            sensor.scan(Pose(0, y, -math.pi/2))
    return sensor


class JunctionGeometryTests(unittest.TestCase):
    def test_topology_metrics_and_rear_exclusion(self):
        for kind, expected in (("T", {"left", "right"}), ("4-way", {"straight", "left", "right"})):
            truth, pose = corridors(kind), Pose(-0.6, 0, 0)
            grid = Sensor(truth).scan(pose)
            before = grid.cells.copy()
            result = detect_junction(grid, pose)
            self.assertIsNotNone(result)
            self.assertEqual(result.kind, kind)
            self.assertEqual({b.kind for b in result.branches}, expected)
            self.assertLessEqual(math.dist(result.pose.xy(), pose.xy()), LOOKAHEAD)
            for branch in result.branches:
                self.assertGreaterEqual(branch.free_length, MIN_LENGTH)
                self.assertGreaterEqual(branch.width, MIN_WIDTH)
                self.assertLessEqual(branch.width, 1.8)
                self.assertGreater(branch.unknown_mass, 0)
                nominal = {"straight": 0, "left": math.pi/2, "right": -math.pi/2}[branch.kind]
                self.assertLessEqual(abs(branch.angle-nominal), math.pi/6+1e-9)
                self.assertTrue(branch.feasible)
                for p in branch.path.poses:
                    self.assertTrue(independent_body_clear(grid, *p.xy(), p.yaw, 0, False))
            np.testing.assert_array_equal(grid.cells, before)

    def test_rotated_corridor_uses_body_relative_angles(self):
        base = corridors("T")
        rotated = Grid(np.rot90(base.cells, -1), base.res, base.ox, base.oy)
        pose = Pose(0, -0.6, math.pi/2)
        junction = detect_junction(Sensor(rotated).scan(pose), pose)
        self.assertIsNotNone(junction)
        self.assertEqual({b.kind for b in junction.branches}, {"left", "right"})
        self.assertTrue(all(abs(abs(b.angle)-math.pi/2) <= math.pi/6 for b in junction.branches))

    def test_narrow_geometry_is_below_side_opening_threshold(self):
        truth = corridors("T", width=.7)
        self.assertIsNone(detect_junction(truth, Pose(-.4, -.05, 0)))

    def test_no_junction_in_room_single_corridor_unknown_or_too_narrow(self):
        for grid, pose in ((room(), Pose(0, 0, 0)),
                           (corridors(width=0.6), Pose(-0.6, 0, 0)),
                           (Grid(np.zeros((80, 80), np.uint8), .1, -4, -4), Pose(0, 0, 0))):
            self.assertIsNone(detect_junction(grid, pose))
        truth = corridors()
        cells = truth.cells.copy()
        yy, _ = np.indices(cells.shape)
        cells[abs(truth.oy+(yy+.5)*truth.res) >= .8] = 2
        self.assertIsNone(detect_junction(Grid(cells, .1, -7, -7), Pose(0, 0, 0)))
        # At least 1.2 m must actually be known free, not just a clear laser ray.
        cells = truth.cells.copy()
        yy, xx = np.indices(cells.shape)
        cells[(abs(-7+(yy+.5)*.1) > 1.0) | (-7+(xx+.5)*.1 > 1.0)] = 0
        self.assertIsNone(detect_junction(Grid(cells, .1, -7, -7), Pose(0, 0, 0)))

    def test_unknown_gain_excludes_known_branch_and_end_walls(self):
        truth, pose = corridors("T"), Pose(-.9, 0, 0)
        grid = mapped_sensor(truth, True).scan(pose)
        junction = detect_junction(grid, pose)
        branches = {b.kind: b for b in junction.branches}
        self.assertGreater(branches["left"].unknown_mass, 0)
        self.assertEqual(branches["right"].unknown_mass, 0)
        self.assertEqual(decide(junction)[0].kind, "left")
        # Fully mapped floor has no gain, including unseen floor behind a wall.
        cells = truth.cells.copy()
        cells[:20] = 0
        cells[20:22] = 2
        known = detect_junction(Grid(cells, .1, -7, -7), pose)
        self.assertTrue(all(b.unknown_mass == 0 for b in known.branches))
        self.assertIsNone(decide(known)[0])

    def test_geometry_can_be_open_but_car_entry_infeasible(self):
        truth, pose = corridors("T"), Pose(0, 0, 0)
        junction = detect_junction(Sensor(truth).scan(pose), pose)
        self.assertIsNotNone(junction)
        self.assertTrue(all(not b.feasible for b in junction.branches))
        self.assertIsNone(decide(junction)[0])

    def test_decision_priority_and_side_score(self):
        pose, grid = Pose(0, 0, 0), room()
        short = sweep(grid, pose, [Segment(0, 1)], 0)
        long = sweep(grid, pose, [Segment(0, 2)], 0)
        straight = Branch("straight", 0, 2, 1.6, .1, short)
        left = Branch("left", math.pi/2, 2, 1.6, 1, short)
        right = Branch("right", -math.pi/2, 2, 1.6, 1, long)
        self.assertIs(decide(Junction(pose, (straight, left, right)))[0], straight)
        self.assertIs(decide(Junction(pose, (replace(straight, path=None), left, right)))[0], left)
        self.assertEqual(decide(Junction(pose, (replace(straight, unknown_mass=0), left, right)))[0].kind, "straight")
        wider = replace(right, width=2)
        self.assertIs(decide(Junction(pose, (left, wider)))[0], wider)
        richer = replace(right, unknown_mass=2)
        self.assertIs(decide(Junction(pose, (left, richer)))[0], richer)

    def test_frontier_prefixes_respect_branch_window(self):
        from core.frontier import select_frontiers
        truth, pose = corridors(), Pose(0, .8, math.pi/2)
        grid = Sensor(truth).scan(pose)
        bias = ((0, 0), math.pi/2)
        targets = select_frontiers(grid, pose, None, (), branch=bias)
        self.assertTrue(targets)
        self.assertTrue(all(in_branch(t.xy, *bias) for t in targets))

    def test_detection_latency_including_infeasible_entries(self):
        timings = []
        for kind in ("T", "4-way"):
            for x in (-1.2, -.6, 0):
                pose = Pose(x, 0, 0)
                grid = Sensor(corridors(kind)).scan(pose)
                for _ in range(10):
                    began = time.perf_counter()
                    detect_junction(grid, pose)
                    timings.append((time.perf_counter()-began)*1000)
        self.assertLessEqual(max(timings), 20)
        print(f"JUNCTION detection: max={max(timings):.3f} ms p99={np.percentile(timings, 99):.3f} ms", flush=True)


class JunctionEpisodes(unittest.TestCase):
    def run_episode(self, kind, expected, right_known=False, refreshed_wall=False, start=Pose(-.9, 0, 0), dwell=4):
        truth, blocked = corridors(kind), corridors(kind, blocked=True)
        sensor = mapped_sensor(truth, right_known)
        executor = DeterministicExecutor()
        nav, robot = Navigator(explore_mode="guided", carrot=False, executor=executor, junction_dwell_s=dwell), Bicycle(start)
        grid = sensor.scan(start)
        nav.update_pose(start, 0)
        nav.update_map(Frame(1, start, grid), 0)
        nav.receive(task("explore"), 0, 0)
        tick_times, detection_times, dwell_times, messages = [], [], [], []
        dwell_pose, changed, commitment = None, False, None
        initial_type = None

        def measured(*args, **kwargs):
            began = time.perf_counter()
            result = detect_junction(*args, **kwargs)
            detection_times.append((time.perf_counter()-began)*1000)
            return result

        with patch("core.navigation.detect_junction", side_effect=measured):
            for step in range(1000):
                now = step*DT
                executor.run_pending()
                if refreshed_wall and nav.state == "junction" and now-nav.junction_at >= 1 and not changed:
                    truth, sensor, changed = blocked, mapped_sensor(blocked, right_known), True
                if step % 4 == 0:
                    grid = sensor.scan(robot.pose)
                nav.update_pose(robot.pose, now)
                nav.update_map(Frame(step+2, robot.pose, grid), now)
                nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(now*1000)}, now, int(now*1000))
                began = time.perf_counter()
                command = nav.tick(now, int(now*1000))
                tick_times.append((time.perf_counter()-began)*1000)
                if nav.state == "junction":
                    self.assertFalse(command.valid)
                    self.assertEqual(command.speed, 0)
                    dwell_times.append(now)
                    if dwell_pose is None:
                        dwell_pose, initial_type = robot.pose, nav.junction.kind
                    self.assertEqual(robot.pose, dwell_pose)
                messages.extend(nav.messages(now, int(now*1000)))
                self.assertGreaterEqual(command.speed, -.15)
                self.assertLessEqual(command.speed, .25)
                self.assertLessEqual(abs(wrap(command.heading-robot.pose.yaw))/.35, 1/.9+1e-9)
                robot.step(command)
                self.assertTrue(independent_body_clear(truth, *robot.pose.xy(), robot.pose.yaw, 0, False))
                self.assertFalse(nav.request, nav.request)
                if nav.junction_bias is not None:
                    commitment = nav.junction_bias
                if nav.junction_decision and f"decision={expected}:" in nav.junction_decision:
                    origin, yaw = commitment
                    depth = ((robot.pose.x-origin[0])*math.cos(yaw)+(robot.pose.y-origin[1])*math.sin(yaw))
                    if depth > 1.6:
                        break
            else:
                self.fail(f"did not enter {expected}: {robot.pose}, {nav.junction_decision}")
        self.assertTrue(dwell_times)
        duration = dwell_times[-1]+DT-dwell_times[0]
        self.assertAlmostEqual(duration, dwell+DT, delta=DT+1e-8)
        self.assertGreaterEqual(duration, 3)
        self.assertLessEqual(duration, 5+DT+1e-8)
        self.assertEqual(len(nav.handled_junctions), 1)
        self.assertIsNone(nav.junction_bias)
        self.assertTrue(any(m.get("state") == "junction" for m in messages))
        self.assertTrue(any(f"decision={expected}:" in m.get("junction_decision", "") for m in messages))
        for m in messages:
            self.assertEqual(decode(encode(m)), m)
        self.assertLessEqual(max(detection_times), 20)
        self.assertLessEqual(np.percentile(tick_times, 99), 5)
        print(f"JUNCTION {kind}{' refreshed-wall' if refreshed_wall else ''}: decision={expected} "
              f"dwell={duration:.2f} s detect_max={max(detection_times):.3f} ms "
              f"tick_p99={np.percentile(tick_times, 99):.3f} ms", flush=True)
        return nav, robot, sensor, now, initial_type

    def test_t_left_only_unexplored(self):
        nav, _, _, _, initial = self.run_episode("T", "left", right_known=True)
        self.assertEqual(initial, "T")
        nav.close()

    def test_four_way_all_open_straight_then_return_without_dwell(self):
        nav, robot, sensor, now, initial = self.run_episode("4-way", "straight")
        self.assertEqual(initial, "4-way")
        handled = list(nav.handled_junctions)
        nav.receive(task("return_home", now), now, int(now*1000))
        crossed = False
        for step in range(1, 1200):
            clock = now+step*DT
            nav.executor.run_pending()
            grid = sensor.scan(robot.pose) if step % 4 == 0 else nav.raw_grid
            nav.update_pose(robot.pose, clock)
            nav.update_map(Frame(2000+step, robot.pose, grid), clock)
            nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(clock*1000)}, clock, int(clock*1000))
            command = nav.tick(clock, int(clock*1000))
            self.assertNotEqual(nav.state, "junction")
            robot.step(command)
            self.assertTrue(independent_body_clear(sensor.truth, *robot.pose.xy(), robot.pose.yaw, 0, False))
            crossed |= robot.pose.x < 0
            if nav.state == "holding":
                break
        self.assertTrue(crossed)
        self.assertEqual(nav.request["kind"], "done")
        self.assertLessEqual(math.dist(robot.pose.xy(), nav.home.xy()), .4)
        self.assertEqual(nav.handled_junctions, handled)
        # A new explore task in the same neighbourhood also remembers it.
        nav.receive(task("explore", clock), clock, int(clock*1000))
        for i in range(12):
            nav.executor.run_pending()
            t = clock+(i+1)*DT
            nav.update_pose(robot.pose, t)
            nav.update_map(Frame(4000+i, robot.pose, grid), t)
            nav.tick(t, int(t*1000))
            self.assertNotEqual(nav.state, "junction")
        nav.session_changed()
        self.assertEqual(nav.handled_junctions, [])
        nav.close()

    def test_four_way_straight_blocked_in_refreshed_map(self):
        nav, _, _, _, initial = self.run_episode("4-way", "left", right_known=True, refreshed_wall=True)
        self.assertEqual(initial, "4-way")
        self.assertIn("best feasible unexplored side", nav.junction_decision)
        nav.close()

    def test_mission_approach_keeps_straight_then_selects_a_side(self):
        # The owner moved approach driving to PF; test only nav's waypoint decisions.
        grid = corridors("T")
        nav = Navigator(synchronous=True)
        start = Pose(-2.4, 0, 0)
        nav.update_pose(start, 0)
        nav.update_map(Frame(1, start, grid), 0)
        nav.receive(task("explore"), 0, 0)
        self.assertFalse(nav.tick(0, 0).valid)
        self.assertEqual(nav.carrot_mode, "straight")
        pose = Pose(-.6, 0, 0)
        nav.update_pose(pose, 1)
        nav.update_map(Frame(2, pose, grid), 1)
        self.assertFalse(nav.tick(1, 1000).valid)
        self.assertEqual(nav.carrot_mode, "side")
        self.assertIsNotNone(nav.mission)
        nav.close()

    def test_dwell_parameter_and_safety_interrupts(self):
        for invalid in (2.99, 5.01, math.inf, math.nan):
            with self.assertRaises(ValueError):
                Navigator(explore_mode="guided", carrot=False, junction_dwell_s=invalid)
        for interrupt in ("stop", "stale", "expiry", "link", "goto"):
            nav, grid, pose = Navigator(explore_mode="guided", carrot=False, synchronous=True, junction_dwell_s=5), corridors(), Pose(-.6, 0, 0)
            nav.update_pose(pose, 0)
            nav.update_map(Frame(1, pose, grid), 0)
            nav.receive(task("explore"), 0, 0)
            self.assertFalse(nav.tick(0, 0).valid)
            self.assertEqual(nav.state, "junction")
            if interrupt == "stop":
                nav.receive({"v": 1, "type": "stop"}, .1, 100)
            elif interrupt == "expiry":
                nav.task["expires_unix_ms"] = 100
            elif interrupt == "link":
                nav.link_loss_s = .1
            elif interrupt == "goto":
                nav.receive(task("goto", goal={"x": 1.5, "y": 0, "tol_m": .2}), .1, 100)
            if interrupt != "stale":
                nav.update_pose(pose, .5)
                nav.update_map(Frame(1, pose, grid), .5)
            nav.tick(.5, 500)
            self.assertNotEqual(nav.state, "junction")
            self.assertIsNone(nav.junction)
            self.assertIsNone(nav.junction_bias)
            nav.close()

    def test_stop_discards_pending_detection_and_no_feasible_entry_falls_back(self):
        grid, pose, executor = corridors("T"), Pose(0, 0, 0), DeterministicExecutor()
        nav = Navigator(explore_mode="guided", carrot=False, executor=executor)
        nav.update_pose(pose, 0)
        nav.update_map(Frame(1, pose, grid), 0)
        nav.receive(task("explore"), 0, 0)
        nav.tick(0, 0)
        future = nav.junction_future
        self.assertIsNotNone(future)
        nav.receive({"v": 1, "type": "stop"}, .1, 100)
        executor.run_pending()
        self.assertTrue(future.cancelled())
        self.assertIsNone(nav.junction_future)
        self.assertEqual(nav.handled_junctions, [])
        nav.close()
        # Both side corridors exist here, but neither entry fits the car.
        nav = Navigator(explore_mode="guided", carrot=False, synchronous=True, planner=lambda *a, **kw: None)
        nav.update_pose(pose, 0)
        nav.update_map(Frame(1, pose, grid), 0)
        nav.receive(task("explore"), 0, 0)
        self.assertFalse(nav.tick(0, 0).valid)
        self.assertEqual(nav.state, "junction")
        nav.update_pose(pose, 4)
        nav.update_map(Frame(1, pose, grid), 4)
        nav.tick(4, 4000)
        self.assertIsNone(nav.junction_bias)
        self.assertNotEqual(nav.state, "junction")
        self.assertIn("decision=frontier:", nav.junction_decision)
        nav.close()

    def test_progress_additions_are_optional_and_bounded(self):
        nav = Navigator(explore_mode="guided", carrot=False, synchronous=True)
        nav.pose = Pose(0, 0, 0)
        old = nav.messages(0, 0)[0]
        self.assertNotIn("junction_decision", old)
        self.assertEqual(decode(encode(old)), old)
        new = {**old, "state": "junction", "junction_decision": "junction T: decision=left: unexplored"}
        self.assertEqual(decode(encode(new)), new)
        for value in (None, 3, "", "x"*513):
            with self.assertRaises(ValueError):
                encode({**new, "junction_decision": value})
        nav.close()


if __name__ == "__main__":
    unittest.main()
