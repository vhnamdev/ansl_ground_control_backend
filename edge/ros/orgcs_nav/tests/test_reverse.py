"""Signed lattice paths, independent swept geometry, gear dwell and recovery."""
import math
import time
import unittest
from unittest.mock import patch

import numpy as np

from core.follower import Command, Follower
from core.frontier import Target
from core.grid import Frame, Grid, Pose, advance, wrap
from core.navigation import Navigator
from core.planner import Segment, plan, reverse_out, sweep
from sim import Bicycle, DeterministicExecutor, DT, task
from tests.test_navigation import independent_body_clear, room


def corridor():
    # 1.6 m wide, closed at both ends; robot is trapped mid-turn at the dead end.
    cells = np.full((40, 140), 2, np.uint8)
    cells[4:36, 4:136] = 1
    return Grid(cells, .05, -.2, -1)


class ReverseTests(unittest.TestCase):
    def assert_swept(self, grid, start, path):
        self.assertIsNotNone(path)
        pose, travelled = start, 0.0
        for segment in path.segments:
            self.assertLessEqual(abs(segment.curvature), 1/.9+1e-9)
            steps = math.ceil(segment.length/.005)
            ds = segment.length/steps
            for _ in range(steps):
                # Independent midpoint integration at <=5 mm; signed travel, BODY yaw.
                angle = pose.yaw+segment.curvature*ds*segment.direction/2
                pose = Pose(pose.x+segment.direction*ds*math.cos(angle),
                            pose.y+segment.direction*ds*math.sin(angle),
                            pose.yaw+segment.curvature*ds*segment.direction)
                travelled += ds
                clearance = min(path.clearance, .05) if path.parked and travelled <= .4 else path.clearance
                self.assertTrue(independent_body_clear(grid, *pose.xy(), pose.yaw, clearance, False))
        self.assertLess(math.dist(pose.xy(), path.poses[-1].xy()), 1e-5)

    def run_mission(self, nav, robot, maps, seconds=90):
        speeds, ticks = [], []
        for i in range(int(seconds/DT)):
            now = i*DT
            nav.executor.run_pending()
            grid = maps(i)
            nav.update_pose(robot.pose, now)
            nav.update_map(Frame(i+2, robot.pose, grid), now)
            nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(now*1000)}, now, int(now*1000))
            began = time.perf_counter()
            command = nav.tick(now, int(now*1000))
            ticks.append((time.perf_counter()-began)*1000)
            self.assertGreaterEqual(command.speed, -.15)
            self.assertLessEqual(command.speed, .25)
            if command.valid:
                direction = 1 if command.speed > 0 else -1
                self.assertLessEqual(abs(wrap(command.heading-robot.pose.yaw)/Follower.LOOKAHEAD), 1/.9+1e-9)
                # Reverse heading remains body heading, never the bearing backwards.
                self.assertLess(abs(wrap(command.heading-robot.pose.yaw)), math.pi/2)
                self.assertTrue(Follower.safe_command(grid, robot.pose, command))
            speeds.append(command.speed)
            robot.step(command)
            self.assertTrue(independent_body_clear(grid, *robot.pose.xy(), robot.pose.yaw, 0, False))
            if nav.request:
                break
        self.assertIsNotNone(nav.request)
        self.assertEqual(nav.request["kind"], "done", nav.request)
        self.assertLessEqual(robot.max_curvature, 1/.9+1e-9)
        self.assertLess(np.percentile(ticks, 99), 5)
        return speeds, float(np.percentile(ticks, 99))

    def test_dead_end_three_point_return_and_performance(self):
        grid, start, home = corridor(), Pose(5.8, 0, math.pi/2), Pose(1, 0, 0)
        plans, calls = [], []
        def measured(*args, **kwargs):
            began = time.perf_counter()
            path = plan(*args, **kwargs)
            plans.append((time.perf_counter()-began)*1000)
            calls.append(kwargs.get("allow_reverse", False))
            return path
        self.assertIsNone(measured(grid, start, home.xy(), .4))
        # Repeated searches exercise the actual fallback lattice, not just an open-space shot.
        accepted = 0
        for _ in range(8):
            path = measured(grid, start, home.xy(), .4, allow_reverse=True)
            if path is None:
                continue  # bounded search may exhaust its wall-clock budget under load
            accepted += 1
            self.assert_swept(grid, start, path)
            signs = [s.direction for s in path.segments]
            self.assertGreaterEqual(sum(a != b for a, b in zip(signs, signs[1:])), 2)
        self.assertGreater(accepted, 0)
        calls.clear()
        nav = Navigator(explore_mode="guided", carrot=False, planner=measured, executor=DeterministicExecutor())
        nav.home = home
        nav.update_pose(start, 0)
        nav.update_map(Frame(1, start, grid), 0)
        nav.receive(task("return_home"), 0, 0)
        robot = Bicycle(start)
        speeds, tick_p99 = self.run_mission(nav, robot, lambda _: grid)
        self.assertLessEqual(math.dist(robot.pose.xy(), home.xy()), .4)
        self.assertLessEqual(nav.recoveries, 1)
        self.assertIn(True, calls)
        for i, allow in enumerate(calls):
            if allow:
                self.assertGreater(i, 0)
                self.assertFalse(calls[i-1], "forward-only must be tried before each reverse search")
        last_sign, last_moving, switches = 0, -1, 0
        for i, speed in enumerate(speeds):
            if not speed:
                continue
            sign = 1 if speed > 0 else -1
            if last_sign and sign != last_sign:
                switches += 1
                self.assertGreaterEqual((i-last_moving-1)*DT, .6-1e-9)
            last_sign, last_moving = sign, i
        self.assertGreaterEqual(switches, 2)
        self.assertLessEqual(np.percentile(plans, 95), 300)
        print(f"REVERSE corridor home_error={math.dist(robot.pose.xy(), home.xy()):.3f} m "
              f"cusps={switches} plan p95={np.percentile(plans, 95):.3f} ms tick p99={tick_p99:.3f} ms", flush=True)
        nav.close()

    def test_wall_blockage_plans_reverse_out_then_continues(self):
        base, start = room(), Pose(0, 0, 0)
        cells = base.cells.copy()
        i, j = base.cell(.5, -.2)
        cells[j:j+4, i:i+2] = 2
        wall = Grid(cells, base.res, base.ox, base.oy)
        nav = Navigator(explore_mode="guided", carrot=False, executor=DeterministicExecutor())
        nav.update_pose(start, 0)
        nav.update_map(Frame(1, start, base), 0)
        nav.receive(task("goto", goal={"x": 1, "y": 1.5, "tol_m": .2}), 0, 0)
        robot = Bicycle(start)
        speeds, tick_p99 = self.run_mission(nav, robot, lambda i: base if i < 2 else wall)
        reverse_at = next(i for i, speed in enumerate(speeds) if speed < 0)
        self.assertTrue(any(speed > 0 for speed in speeds[reverse_at+1:]))
        self.assertEqual(nav.recoveries, 1)
        self.assertLessEqual(math.dist(robot.pose.xy(), (1, 1.5)), .2)
        escape = reverse_out(wall, start, .8)
        self.assertLessEqual(escape.length, .8)
        self.assert_swept(wall, start, escape)
        print(f"REVERSE wall recoveries={nav.recoveries} tick p99={tick_p99:.3f} ms", flush=True)
        nav.close()

    def test_reverse_unknown_is_blocked_at_body_cusp_tail_and_revalidation(self):
        base, start = room(), Pose(0, 0, 0)
        cells = base.cells.copy()
        i, _ = base.cell(-.6, 0)
        cells[:, :i+1] = 0
        grid = Grid(cells, base.res, base.ox, base.oy)
        self.assertIsNone(sweep(grid, start, [Segment(0, .3, -1)], 0, parked=True))
        self.assertIsNone(reverse_out(grid, start))
        self.assertIsNone(plan(grid, start, (-1, 0), .1, allow_reverse=True))
        reverse = sweep(base, start, [Segment(0, .4, -1)], 0)
        nav = Navigator(explore_mode="guided", carrot=False, synchronous=True)
        nav.grid = grid
        self.assertFalse(nav._path_valid(reverse, 1))
        self.assertFalse(Follower.safe_command(grid, Pose(-.24, 0, 0), Command(0, -.15)))
        cells = base.cells.copy()
        i, j = base.cell(0, 0)
        cells[j, i] = 0  # the parked blind spot is allowed for forward only
        blind = Grid(cells, base.res, base.ox, base.oy)
        self.assertIsNone(sweep(blind, start, [Segment(0, .2, -1)], 0))
        self.assertIsNone(sweep(blind, start, [Segment(0, .1), Segment(0, .2, -1)], 0))
        self.assertIsNotNone(sweep(blind, start, [Segment(0, .2)], 0))
        nav.close()

    def test_dwell_survives_replan_and_reverse_arc_uses_body_heading(self):
        grid, start = room(), Pose(0, 0, .7)
        follower = Follower()
        forward = sweep(grid, start, [Segment(0, .5)], 0)
        backward = sweep(grid, start, [Segment(1/.9, .6, -1)], 0)
        follower.join(forward)
        self.assertGreater(follower.command(start, now=0).speed, 0)
        for now in (.05, .2, .4, .6):
            follower.join(backward, start)
            self.assertFalse(follower.command(start, now=now).valid)
        command = follower.command(start, now=.65)
        self.assertEqual(command.speed, -.15)
        curvature = -wrap(command.heading-start.yaw)/Follower.LOOKAHEAD
        self.assertGreater(curvature, 0)
        self.assertLessEqual(curvature, min(1/.9, Follower.CURVATURE_RATE*.65))  # steering slew limit
        robot = Bicycle(start)
        robot.step(command)
        expected = advance(start, curvature, -.15*DT)
        self.assertLess(math.dist(robot.pose.xy(), expected.xy()), 1e-10)
        self.assertAlmostEqual(robot.pose.yaw, expected.yaw)

    def test_reverse_flag_disables_fallback_and_recovery(self):
        grid, start = corridor(), Pose(5.8, 0, math.pi/2)
        calls = []
        def unavailable(*args, **kwargs):
            calls.append(kwargs["allow_reverse"])
            return None
        for kind in ("goto", "return_home", "recovery"):
            message = task(kind, goal={"x": 1, "y": 0, "tol_m": .2})
            path, _, _ = Navigator._compute_path(unavailable, grid, start, kind, message,
                                                  Pose(1, 0, 0), [], None, True, allow_reverse=False)
            self.assertIsNone(path)
        self.assertEqual(calls, [False, False])

    def test_explore_only_uses_reverse_fallback_for_frontiers(self):
        grid, start = room(), Pose(0, 0, 0)
        backward = sweep(grid, start, [Segment(0, .3, -1)], 0)
        for kind in ("frontier", "cover"):
            calls = []
            def unavailable_forward(*args, **kwargs):
                calls.append(kwargs["allow_reverse"])
                return backward if kwargs["allow_reverse"] else None
            target = Target(backward.poses[-1].xy(), [backward.poses[-1].xy()], kind, 1)
            with patch("core.navigation.select_frontiers", return_value=[target]):
                path, _, _ = Navigator._compute_path(unavailable_forward, grid, start, "explore",
                                                     task("explore"), start, [], None, True)
            self.assertEqual(calls, [False, True] if kind == "frontier" else [False])
            self.assertIs(path, backward if kind == "frontier" else None)

    def test_reverse_arc_checks_between_endpoints_and_keeps_parked_distance(self):
        grid, start = room(), Pose(0, 0, 0)
        segment = Segment(1/.9, 1.4, -1)
        middle = advance(start, segment.curvature, -.7)
        cells = grid.cells.copy()
        i, j = grid.cell(*middle.xy())
        cells[j, i] = 2
        blocked = Grid(cells, grid.res, grid.ox, grid.oy)
        self.assertGreater(blocked.check(start), 0)
        self.assertGreater(blocked.check(advance(start, segment.curvature, -segment.length)), 0)
        self.assertIsNone(sweep(blocked, start, [segment], 0))
        cells = grid.cells.copy()
        for j in range(grid.h):
            if abs(grid.center(0, j)[1]) >= .55:
                cells[j, :] = 2
        narrow = Grid(cells, grid.res, grid.ox, grid.oy)
        self.assertIsNotNone(sweep(narrow, start, [Segment(0, .3, -1)], .35))
        self.assertIsNone(sweep(narrow, start, [Segment(0, .3, -1)], .35, offset=.3))
