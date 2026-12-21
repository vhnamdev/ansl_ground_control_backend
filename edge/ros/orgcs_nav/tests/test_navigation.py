import base64
from concurrent.futures import Future
from dataclasses import asdict
import json
import math
import unittest
import zlib

import numpy as np

from core.contract import decode, encode
from core.follower import Command, Follower
from core.frontier import in_sector, select_frontiers
from core.grid import Frame, Grid, HEADER, Pose, advance
from core.navigation import Navigator
from core.planner import CLEARANCES, Segment, plan, reverse_safe, sweep
from sim import Bicycle, DT, FIXTURES, Sensor, episode, fixtures, task


def room(size=120):
    a = np.ones((size, size), np.uint8)
    a[[0, -1], :] = a[:, [0, -1]] = 2
    return Grid(a, 0.1, -size*0.05, -size*0.05)


def ready(kind="goto", goal=(2, 0), grid=None, pose=Pose(0, 0, 0), **kwargs):
    nav = Navigator(explore_mode="guided", carrot=False, synchronous=True, **kwargs)
    grid = grid or room()
    nav.update_pose(pose, 0)
    nav.update_map(Frame(1, pose, grid), 0)
    extra = {"goal": {"x": goal[0], "y": goal[1], "tol_m": 0.2}} if kind == "goto" else {}
    nav.receive(task(kind, **extra), 0, 0)
    return nav, grid


def feed(nav, grid, pose, now, heartbeat=True):
    nav.update_pose(pose, now)
    nav.update_map(Frame(1, pose, grid), now)
    if heartbeat:
        nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(now*1000)}, now, int(now*1000))
    return nav.tick(now, int(now*1000))


def independent_body_clear(grid, x, y, yaw, clearance, allow_unknown):
    """Independent SAT: project rectangle corners and full cell squares."""
    c, s = math.cos(yaw), math.sin(yaw)
    hl, hw = 0.35+clearance, 0.225+clearance
    corners = [(x+a*c-b*s, y+a*s+b*c) for a in (-hl, hl) for b in (-hw, hw)]
    lo = grid.cell(min(p[0] for p in corners), min(p[1] for p in corners))
    hi = grid.cell(max(p[0] for p in corners), max(p[1] for p in corners))
    for j in range(lo[1], hi[1]+1):
        for i in range(lo[0], hi[0]+1):
            if not 0 <= i < grid.w or not 0 <= j < grid.h:
                return False
            value = grid.cells[j, i]
            if value == 1 or (value == 0 and allow_unknown):
                continue
            a, b = grid.ox+i*grid.res, grid.oy+j*grid.res
            box = [(a, b), (a+grid.res, b), (a, b+grid.res), (a+grid.res, b+grid.res)]
            overlap = True
            for ax, ay in ((1, 0), (0, 1), (c, s), (-s, c)):
                u = [px*ax+py*ay for px, py in corners]
                v = [px*ax+py*ay for px, py in box]
                if max(u) < min(v) or max(v) < min(u):
                    overlap = False
                    break
            if overlap:
                return False
    return True


class ContractTests(unittest.TestCase):
    def test_all_messages_roundtrip(self):
        nav, grid = ready()
        nav.tick(0, 0)
        samples = [task("goto", goal={"x": 2, "y": 0, "tol_m": 0.2}),
                   task("explore", sector=asdict(Pose(1, 2, 3)), max_time_s=5), task("hold"), task("return_home"),
                   {"v": 1, "type": "heartbeat", "unix_ms": 10}, {"v": 1, "type": "stop"},
                   {"v": 1, "type": "reset_home"}, *nav.messages(0, 0)]
        nav._ask("stuck", "test reason")
        samples += nav.messages(2, 2000)
        for m in samples:
            self.assertEqual(decode(encode(m)), m)

    def test_reject_malformed(self):
        malformed = [b"", b"\xff", b"[]", b"{}", b"{"*100, b"x"*8193,
                     b'{"v":1,"v":1,"type":"stop"}', b'{"v":true,"type":"stop"}',
                     b'{"v":1,"type":"heartbeat","unix_ms":1.5}',
                     b'{"v":1,"type":"unknown"}', b'{"v":1,"type":"stop","x":NaN}']
        for raw in malformed:
            with self.subTest(raw=raw[:50]), self.assertRaises(ValueError):
                decode(raw)
        for changes in ({"speed_mps": 0.251}, {"speed_mps": -0.1}, {"kind": "goto"},
                        {"expires_unix_ms": True}, {"sector": {"x": 0, "y": 0}},
                        {"speed_mps": math.inf}, {"max_time_s": 0}, {"kind": []}):
            with self.subTest(changes=changes), self.assertRaises(ValueError):
                encode({**task("explore"), **changes})

    def test_olm2_real_frames_and_pose(self):
        for m in json.loads(FIXTURES.read_text())["maps"]:
            p = m["pose"]
            raw = HEADER.pack(b"OLM2", 19, m["resolution_m"], m["origin_x_m"], m["origin_y_m"],
                              m["width"], m["height"], p["x_m"], p["y_m"], p["yaw_rad"])
            from core.grid import decode_olm2
            frame = decode_olm2(raw+base64.b64decode(m["cells_zlib_b64"]))
            self.assertEqual(frame.grid.cells.shape, (m["height"], m["width"]))
            self.assertEqual(frame.seq, 19)
            raw = HEADER.pack(b"OLM2", 19, .1, 0, 0, 0, 0, 1, 2, 3)
            self.assertIsNone(decode_olm2(raw).grid)
            self.assertEqual(decode_olm2(raw).pose, Pose(1, 2, 3))

    def test_olm2_rejects_bad_frames_and_bombs(self):
        from core.grid import decode_olm2
        header = lambda w, h, res=.1: HEADER.pack(b"OLM2", 1, res, 0, 0, w, h, 0, 0, 0)
        for b in (b"", b"bad"*20, header(0, 1), header(0, 0)+b"x", header(100000, 100000),
                  header(1, 1, math.nan), header(1, 1)+zlib.compress(b"\x03"),
                  header(1, 1)+zlib.compress(b"\x01"*100000), header(1, 1)+b"invalid",
                  header(1, 1)+zlib.compress(b"\x01")+b"junk",
                  header(1, 1)+zlib.compress(b"\x01")[:-1]):
            with self.subTest(size=len(b)), self.assertRaises(ValueError):
                decode_olm2(b)


class PlannerTests(unittest.TestCase):
    def assert_path_safe(self, grid, start, path):
        self.assertIsNotNone(path)
        self.assertIn(path.clearance, CLEARANCES)
        p, travelled = start, 0.0
        for segment in path.segments:
            self.assertLessEqual(abs(segment.curvature), 1/.9+1e-9)
            n = math.ceil(segment.length/.005)
            ds = segment.length/n*segment.direction
            for _ in range(n):
                yaw_mid = p.yaw+segment.curvature*ds/2
                p = Pose(p.x+ds*math.cos(yaw_mid), p.y+ds*math.sin(yaw_mid), p.yaw+segment.curvature*ds)
                travelled += abs(ds)
                clearance = min(path.clearance, .05) if path.parked and travelled <= .4 else path.clearance
                self.assertTrue(independent_body_clear(grid, p.x, p.y, p.yaw, clearance,
                                                       segment.direction > 0 and path.length-travelled <= .3+1e-8))
        self.assertLess(math.dist(p.xy(), path.poses[-1].xy()), 1e-5)

    def test_lab_start_paths_swept_independently(self):
        for name, grid, pose in fixtures():
            before, accepted = grid.cells.copy(), 0
            for candidate in select_frontiers(grid, pose, pose, [pose.xy()]):
                path = plan(grid, pose, candidate.xy, .3, max_expansions=500)
                if path:
                    self.assert_path_safe(grid, pose, path)
                    accepted += 1
            self.assertGreater(accepted, 0, name)
            np.testing.assert_array_equal(grid.cells, before)

    def test_wall_detour_and_open_space(self):
        g = room()
        i, j = g.cell(1.2, -.6)
        g.cells = g.cells.copy()
        g.cells[j:j+12, i:i+3] = 2
        g.prepare()
        path = plan(g, Pose(0, 0, 0), (3, 0), max_expansions=1500)
        self.assert_path_safe(g, Pose(0, 0, 0), path)
        self.assertTrue(any(abs(s.curvature) > 0 for s in path.segments))

    def test_clearance_fallbacks(self):
        for half, expected in ((1.1, .35), (.55, .25), (.4, .1), (.3, 0)):
            g = room()
            g.cells = g.cells.copy()
            for j in range(g.h):
                if abs(g.center(0, j)[1]) >= half:
                    g.cells[j, :] = 2
            g.prepare()
            path = plan(g, Pose(0, 0, 0), (2, 0), max_expansions=100)
            self.assert_path_safe(g, Pose(0, 0, 0), path)
            self.assertEqual(path.clearance, expected)

    def test_unknown_tail_and_no_obstacle_clearing(self):
        g = room()
        g.cells = g.cells.copy()
        g.cells[:, g.cell(1.9, 0)[0]:] = 0
        g.prepare()
        self.assertIsNotNone(sweep(g, Pose(0, 0, 0), [Segment(0, 1.4)], .25))
        self.assertIsNone(sweep(g, Pose(0, 0, 0), [Segment(0, 2.0)], .25))
        g.cells = g.cells.copy()
        g.cells[:, g.cell(1.9, 0)[0]:] = 2
        g.prepare()
        self.assertIsNone(sweep(g, Pose(0, 0, 0), [Segment(0, 1.4)], .25))
        i, j = g.cell(0, 0)
        g.cells = g.cells.copy()
        g.cells[j, i] = 2
        g.prepare()
        self.assertIsNone(plan(g, Pose(0, 0, 0), (2, 0), max_expansions=5))

    def test_sector_frontier_and_coverage_exclusion(self):
        g = room(60)
        g.cells = g.cells.copy()
        g.cells[:, g.cell(1.5, 0)[0]:] = 0
        sector, start = Pose(0, 0, 0), Pose(0, 0, 0)
        g.prepare()
        targets = select_frontiers(g, start, sector, [start.xy()])
        self.assertTrue(targets)
        self.assertTrue(all(in_sector(*t.xy, sector) for t in targets))
        self.assertTrue(any(t.kind == "frontier" for t in targets))
        self.assertFalse(in_sector(.299, 0, sector))
        self.assertTrue(in_sector(.3, 0, sector))

    def test_reverse_checks_behind_body_and_distance_cap(self):
        g, p = room(), Pose(0, 0, 0)
        self.assertTrue(reverse_safe(g, p))
        self.assertFalse(reverse_safe(g, p, .401))
        i, j = g.cell(-.62, 0)
        g.cells = g.cells.copy()
        g.cells[j, i] = 2
        g.prepare()
        self.assertFalse(reverse_safe(g, p))
        g.cells = g.cells.copy()
        g.cells[j, i] = 0
        g.prepare()
        self.assertFalse(reverse_safe(g, p))


class MissionTests(unittest.TestCase):
    def test_goto_two_metres(self):
        nav, grid = ready()
        robot = Bicycle(Pose(0, 0, 0))
        driven = []
        for i in range(300):
            command = feed(nav, grid, robot.pose, i*DT)
            robot.step(command)
            driven.append(command.speed)
            if nav.state == "holding":
                break
        self.assertEqual(nav.request["kind"], "done")
        self.assertLessEqual(math.dist(robot.pose.xy(), (2, 0)), .2)
        self.assertTrue(all(s > 0 for s in driven[:-1]), "no stop between periodic replans")
        self.assertLessEqual(robot.max_speed, .25)
        self.assertLessEqual(robot.max_curvature, 1/.9)

    def test_async_replanning_keeps_following_and_stop_discards_future(self):
        class Executor:
            def submit(self, fn, *args):
                self.future = Future()
                self.fn, self.args = fn, args
                return self.future
        executor = Executor()
        nav, grid = ready(executor=executor)
        self.assertFalse(feed(nav, grid, Pose(0, 0, 0), 0).valid)
        executor.future.set_result(executor.fn(*executor.args))
        self.assertTrue(feed(nav, grid, Pose(0, 0, 0), .05).valid)
        self.assertTrue(feed(nav, grid, Pose(.2, 0, 0), 1.1).valid)
        self.assertFalse(executor.future.done())
        self.assertTrue(feed(nav, grid, Pose(.21, 0, 0), 1.15).valid)
        nav.receive({"v": 1, "type": "stop"}, 1.16, 1160)
        self.assertFalse(nav.tick(1.16, 1160).valid)
        self.assertIsNone(nav.planning)

    def test_stuck_three_attempts_then_request_repeats(self):
        nav, g = ready()
        reverse, reverse_budgets, reverse_distance = [], [], 0.0
        for i in range(900):
            now = i*DT
            cmd = feed(nav, g, Pose(0, 0, 0), now)
            if cmd.speed < 0:
                reverse.append(cmd)
                reverse_distance += -cmd.speed*DT
            elif reverse_distance:
                reverse_budgets.append(reverse_distance)
                reverse_distance = 0.0
            if nav.request:
                break
        self.assertEqual(nav.request["kind"], "stuck")
        self.assertEqual(nav.recoveries, 3)
        self.assertTrue(reverse)
        self.assertTrue(reverse_budgets)
        self.assertLessEqual(max(reverse_budgets), .4)
        self.assertTrue(all(c.speed == -.15 and c.heading == 0 for c in reverse))
        self.assertFalse(nav.command.valid)
        r1 = [m for m in nav.messages(now, int(now*1000)) if m["type"] == "request"][0]
        self.assertFalse([m for m in nav.messages(now+1.9, 0) if m["type"] == "request"])
        r2 = [m for m in nav.messages(now+2, 0) if m["type"] == "request"][0]
        self.assertEqual(r1["request_id"], r2["request_id"])

    def test_link_loss_abandons_task_returns_then_holds(self):
        nav, g = ready(goal=(4, 0), link_loss_s=2)
        robot, returning = Bicycle(Pose(0, 0, 0)), False
        for i in range(2000):
            now = i*DT
            cmd = feed(nav, g, robot.pose, now, heartbeat=now < 8)
            robot.step(cmd)
            returning |= nav.link_return
            if returning and nav.state == "holding":
                break
        self.assertTrue(returning)
        self.assertEqual(nav.state, "holding")
        self.assertEqual(nav.request["kind"], "link_lost_returning")
        self.assertLessEqual(math.dist(robot.pose.xy(), (0, 0)), .4)
        self.assertFalse(nav.tick(now+1, int(now*1000)).valid)

    def test_link_loss_while_waiting_also_returns(self):
        nav, grid = ready(link_loss_s=1)
        nav._ask("decide", "Waiting for the next task")
        nav.update_pose(Pose(.5, 0, math.pi), 1.1)
        nav.update_map(Frame(1, nav.pose, grid), 1.1)
        self.assertTrue(nav.tick(1.1, 1100).valid)
        self.assertTrue(nav.link_return)
        self.assertEqual(nav.request["kind"], "link_lost_returning")

    def test_stale_pose_and_map_neutral_at_deadline(self):
        for stale in ("pose", "map"):
            nav, grid = ready()
            self.assertTrue(nav.tick(0, 0).valid)
            deadline = .51 if stale == "pose" else 1.51
            if stale == "pose":
                nav.update_map(Frame(1, Pose(0, 0, 0), None), deadline)
            else:
                nav.update_pose(Pose(0, 0, 0), deadline)
            self.assertFalse(nav.tick(deadline, int(deadline*1000)).valid)  # neutral at once
            self.assertIsNone(nav.request)  # brief gap: hold still, no error yet
            self.assertFalse(nav.tick(deadline+2.1, int((deadline+2.1)*1000)).valid)
            self.assertEqual(nav.request["kind"], "error")  # lasting gap -> error

    def test_stale_gap_heals_and_resumes_the_same_task(self):
        nav, grid = ready()
        self.assertTrue(nav.tick(0, 0).valid)
        self.assertFalse(nav.tick(.6, 600).valid)
        self.assertFalse(nav.tick(2.7, 2700).valid)
        self.assertEqual(nav.request["kind"], "error")
        nav.update_pose(nav.pose, 2.8)
        nav.update_map(Frame(2, nav.pose, grid), 2.8)
        nav.receive({"v": 1, "type": "heartbeat", "unix_ms": 2800}, 2.8, 2800)
        nav.tick(2.8, 2800)
        self.assertIsNone(nav.request)
        self.assertNotEqual(nav.state, "waiting")

    def test_pose_only_is_liveness_not_map_or_pose_substitute(self):
        nav, grid = ready()
        nav.update_pose(Pose(0, 0, 0), .4)
        nav.update_map(Frame(1, Pose(99, 99, 0), None), .4)
        self.assertIs(nav.raw_grid, grid)  # nav.grid is the unknown-padded copy
        self.assertTrue(nav.tick(.4, 400).valid)
        self.assertEqual(nav.pose, Pose(0, 0, 0))

    def test_stop_hold_expiry_max_time_and_new_task(self):
        for message in ({"v": 1, "type": "stop"}, task("hold")):
            nav, grid = ready()
            nav.tick(0, 0)
            nav.receive(message, .1, 100)
            self.assertFalse(nav.tick(.1, 100).valid)
            self.assertIsNone(nav.request)
        for expiry in (True, False):
            nav, grid = ready()
            nav.task.update({"expires_unix_ms": 100} if expiry else {"max_time_s": 1})
            self.assertFalse(feed(nav, grid, Pose(0, 0, 0), 1.1).valid)
            self.assertEqual(nav.request["kind"], "decide")
            nav.receive(task("goto", goal={"x": 1, "y": 0, "tol_m": .2}), 1.2, 1200)
            self.assertTrue(feed(nav, grid, Pose(0, 0, 0), 1.2).valid)
            self.assertIsNone(nav.request)

    def test_session_and_reset_home(self):
        for source in ("odom", "map"):
            nav, grid = ready()
            nav.update_pose(Pose(0, 0, 0), 0, stamp=10)
            nav.update_map(Frame(10, nav.pose, grid), 0)
            if source == "odom":
                nav.update_pose(Pose(0, 0, 0), .1, stamp=1)
            else:
                nav.update_map(Frame(1, nav.pose, grid), .1)
            self.assertFalse(nav.tick(.1, 100).valid)
            self.assertEqual(nav.request["kind"], "error")
            self.assertIsNone(nav.home)
        nav, grid = ready()
        home = nav.home
        nav.receive(task("goto", goal={"x": 1, "y": 0, "tol_m": .2}), 0, 0)
        self.assertEqual(nav.home, home)
        nav.receive({"v": 1, "type": "reset_home"}, 0, 0)
        nav.update_pose(Pose(1, 1, 0), 0)
        nav.receive(task("return_home"), 0, 0)
        self.assertEqual(nav.home, Pose(1, 1, 0))

    def test_gps_session_change_waits_for_set_home(self):
        def restarted(outdoor):
            nav, grid = ready()
            nav.receive(task("return_home", outdoor=outdoor), 0, 0)
            nav.update_pose(Pose(0, 0, 0), 1, stamp=10)
            nav.update_pose(Pose(0, 0, 0), 2, stamp=1)  # SLAM restarted
            return nav, grid
        nav, grid = restarted(False)
        self.assertEqual(nav.request["kind"], "error")  # indoors: unchanged
        nav, grid = restarted(True)
        self.assertIsNone(nav.request)
        self.assertIsNone(nav.home)
        self.assertFalse(nav.tick(5, 100).valid)  # still waiting, holding
        self.assertIsNone(nav.request)
        nav.receive({"v": 1, "type": "set_home", "x": 1.0, "y": 2.0, "slam_session": nav.session-1}, 5, 0)
        self.assertIsNone(nav.home)  # stale session ignored
        nav.receive({"v": 1, "type": "set_home", "x": 1.0, "y": 2.0, "slam_session": nav.session}, 5, 0)
        self.assertEqual((nav.home.x, nav.home.y), (1.0, 2.0))
        self.assertEqual(nav.state, "planning")
        self.assertIsNone(nav.home_wait_until)
        nav, grid = restarted(True)
        nav.tick(2+11, 100)  # no set_home in time: the old error ask
        self.assertEqual(nav.request["kind"], "error")
        self.assertIn("SLAM session changed", nav.request["reason"])

    def test_outdoor_return_home_waits_for_set_home(self):
        nav, grid = ready()
        nav.receive(task("return_home", outdoor=True), 0, 0)
        nav.update_pose(Pose(0, 0, 0), 1, stamp=10)
        nav.state = "returning"
        nav.update_pose(Pose(0, 0, 0), 2, stamp=1)
        self.assertIsNone(nav.request)
        self.assertEqual(nav.state, "stalled")
        nav.receive({"v": 1, "type": "set_home", "x": 1.0, "y": 2.0, "slam_session": nav.session}, 3, 0)
        self.assertEqual((nav.home.x, nav.home.y), (1.0, 2.0))
        self.assertEqual(nav.state, "planning")

    def test_set_home_does_not_resume_a_paused_task(self):
        nav, grid = ready()
        nav.receive(task("return_home", outdoor=True), 0, 0)
        nav.update_pose(Pose(0, 0, 0), 1, stamp=10)
        nav._ask("stuck", "x")  # open request, state waiting
        nav.update_pose(Pose(0, 0, 0), 2, stamp=1)
        self.assertEqual(nav.request["kind"], "error")  # old behaviour, no wait
        self.assertIsNone(nav.home_wait_until)
        nav.receive({"v": 1, "type": "set_home", "x": 1.0, "y": 2.0, "slam_session": nav.session}, 3, 0)
        self.assertEqual(nav.state, "waiting")
        self.assertFalse(nav.tick(3, 100).valid)

    def test_map_blockage_drops_path_and_recovers(self):
        nav, grid = ready()
        self.assertTrue(nav.tick(0, 0).valid)
        changed = Grid(grid.cells, grid.res, grid.ox, grid.oy)
        i, j = changed.cell(.8, 0)
        changed.cells = changed.cells.copy()
        changed.cells[j-8:j+8, i:i+2] = 2
        changed.prepare()
        nav.planner = lambda *args, **kwargs: None
        nav.update_map(Frame(2, nav.pose, changed), .1)
        nav.update_pose(nav.pose, .1)
        self.assertFalse(nav.tick(.1, 100).valid)
        self.assertEqual(nav.recoveries, 1)
        self.assertEqual(nav.state, "recovering")
        # Blockage starts a planned escape; changing gear first requires neutral.
        for now in (.15, .8):
            nav.update_map(Frame(2, nav.pose, changed), now)
            nav.update_pose(nav.pose, now)
            command = nav.tick(now, int(now*1000))
            self.assertEqual(command.speed, 0.0 if now == .15 else -.15)


class SimulatorTests(unittest.TestCase):
    def test_bicycle_clamps_commands_and_reverse_can_steer(self):
        robot = Bicycle(Pose(0, 0, 0))
        for _ in range(200):
            robot.step(Command(99, 10))
        yaw = robot.pose.yaw
        for _ in range(40):
            robot.step(Command(robot.pose.yaw, -2))
        self.assertEqual(robot.pose.yaw, yaw)
        robot.step(Command(robot.pose.yaw-.2, -.15))
        self.assertNotEqual(robot.pose.yaw, yaw)
        self.assertLessEqual(robot.max_speed, .25)
        self.assertLessEqual(robot.max_curvature, 1/.9)

    def test_sensor_occlusion(self):
        g = room()
        i, j = g.cell(1, 0)
        g.cells = g.cells.copy()
        g.cells[:, i] = 2
        g.prepare()
        sensor = Sensor(g)
        seen = sensor.scan(Pose(0, 0, 0))
        self.assertEqual(seen.cells[j, i], 2)
        self.assertEqual(seen.cells[j, i+1], 0)

    def test_both_lab_explore_then_return_home(self):
        for name, grid, pose in fixtures():
            with self.subTest(map=name):
                metrics = episode(grid, pose, 180)
                print("EPISODE", name, json.dumps(metrics, sort_keys=True), flush=True)
                self.assertEqual(metrics["state"], "holding")
                self.assertEqual(metrics["request"], "done")
                self.assertIsNotNone(metrics["explored_at_s"])
                self.assertEqual(metrics["remaining_targets"], 0)
                self.assertGreater(metrics["coverage_pct"], 15)
                self.assertGreater(metrics["coverage_pct"], metrics["initial_coverage_pct"])
                self.assertGreater(metrics["path_length_m"], .8)
                self.assertLessEqual(metrics["home_error_m"], .4)
                self.assertLessEqual(metrics["max_speed_mps"], .25)
                self.assertLessEqual(metrics["max_curvature"], 1/.9+1e-9)


if __name__ == "__main__":
    unittest.main()
