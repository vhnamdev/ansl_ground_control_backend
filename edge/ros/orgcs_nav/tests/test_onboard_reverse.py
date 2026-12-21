"""Robot-side reverse: nav asks the edge locally (no web round trip) and re-plans from its result."""
import math
import unittest

import numpy as np

from core.contract import decode, encode
from core.grid import Grid, Pose
from core.navigation import Navigator
from tests.test_mission_mode import ready
from tests.test_navigation import feed, room


def dead_end(free=0.9):
    grid = room(120)
    yy, xx = np.indices(grid.cells.shape)
    x, y = grid.ox+(xx+.5)*grid.res, grid.oy+(yy+.5)*grid.res
    cells = np.where((x < free) & (abs(y) < .6), 1, 2).astype(np.uint8)
    return ready(Grid(cells, grid.res, grid.ox, grid.oy))


def block(nav, grid, start=0.0):
    t = start
    for t in (start, start+.9, start+1.8, start+2.7, start+3.6):
        feed(nav, grid, nav.pose, t)
    return t


def sent(nav, now):
    return [m for m in nav.messages(now, int(now*1000)) if m["type"] == "reverse"]


def result(nav, seq, status="done", travelled=2.0, now=5.0, **extra):
    msg = {"v": 1, "type": "reverse_result", "task_id": nav.task["task_id"], "seq": seq, "status": status,
           "travelled_m": travelled, **extra}
    nav.receive(decode(encode(msg)), now, int(now*1000))


class OnboardReverseTests(unittest.TestCase):
    def test_blocked_sends_local_reverse_instead_of_web_ask(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        self.assertIsNone(nav.request)
        self.assertEqual(nav.state, "reversing")
        self.assertIsNone(nav.mission)
        [m] = sent(nav, t)
        self.assertEqual((m["seq"], m["distance_m"], m["steer"]), (1, 2.0, -1))  # left>=right ties go left
        self.assertEqual(decode(encode(m)), m)
        self.assertFalse(feed(nav, grid, nav.pose, t+1).valid)
        self.assertEqual(nav.state, "reversing")
        self.assertEqual(sent(nav, t+2)[0]["seq"], 1)  # retransmitted until the result arrives

    def _rear_wall(self, behind, unknown=False):
        nav, grid = dead_end()
        cells = grid.cells.copy()
        yy, xx = np.indices(cells.shape)
        x = grid.ox+(xx+.5)*grid.res
        cells[(x < -0.35-behind)] = 2 if not unknown else 0  # body rear is 0.35 m behind the pose
        return nav, Grid(cells, grid.res, grid.ox, grid.oy)

    def test_rear_check_limits_distance_or_refuses(self):
        for behind, want in ((1.5, 1.1), (0.6, None)):
            nav, grid = self._rear_wall(behind)
            t = block(nav, grid)
            if want is None:
                self.assertEqual(sent(nav, t), [])
                self.assertEqual(nav.request["kind"], "stuck")
                self.assertIn("rear free", nav.request["reason"])
            else:
                self.assertAlmostEqual(sent(nav, t)[0]["distance_m"], want, delta=0.1)

    def test_unknown_rear_counts_as_passable(self):
        nav, grid = self._rear_wall(0.5, unknown=True)
        self.assertEqual(sent(nav, block(nav, grid))[0]["distance_m"], 2.0)

    def test_steer_toward_the_open_side_and_straight_when_tail_tight(self):
        grid = room(120)
        cells = grid.cells.copy()
        cells[grid.cell(0, 0)[1]+8:, :] = 2  # wall 0.8 m to the left (y>0.8)
        wall_left = Grid(cells, grid.res, grid.ox, grid.oy)
        self.assertEqual(Navigator._reverse_steer(wall_left, Pose(0, 0, 0)), 1)  # nose to the right = wheels left
        mirrored = Grid(cells[::-1].copy(), grid.res, grid.ox, grid.oy)
        self.assertEqual(Navigator._reverse_steer(mirrored, Pose(0, 0, 0)), -1)
        cells[grid.cell(-.35, -.2)[1], grid.cell(-.35, -.2)[0]] = 2  # tail side tight on the right
        self.assertEqual(Navigator._reverse_steer(Grid(cells, grid.res, grid.ox, grid.oy), Pose(0, 0, 0)), 0)

    def test_done_replans_with_straight_skipped(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        result(nav, 1, now=t+3)
        self.assertEqual(nav.state, "planning")
        self.assertTrue(nav.carrot_skip_straight)
        self.assertIsNone(nav.request)
        self.assertEqual(sent(nav, t+4), [])
        feed(nav, grid, nav.pose, t+5)
        self.assertNotEqual(nav.state, "reversing")

    def test_failed_result_asks_stuck(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        result(nav, 1, "failed", 0.0, now=t+1, reason="operator manual session active")
        self.assertEqual(nav.request["kind"], "stuck")
        self.assertIn("operator manual session active", nav.request["reason"])
        self.assertEqual(nav.state, "waiting")

    def test_stale_or_foreign_result_is_ignored(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        result(nav, 7, now=t+1)
        self.assertEqual(nav.state, "reversing")
        msg = {"v": 1, "type": "reverse_result", "task_id": "other", "seq": 1, "status": "done", "travelled_m": 2.0}
        nav.receive(msg, t+1, 0)
        self.assertEqual(nav.state, "reversing")

    def test_no_result_for_20_s_asks_stuck(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        feed(nav, grid, nav.pose, t+19)
        self.assertEqual(nav.state, "reversing")
        feed(nav, grid, nav.pose, t+21)
        self.assertEqual(nav.request["kind"], "stuck")

    def test_three_reverses_without_progress_ask_stuck(self):
        nav, grid = dead_end()
        t = 0.0
        for n in (1, 2, 3):
            t = block(nav, grid, t+1)
            self.assertEqual(nav.state, "reversing", n)
            self.assertEqual(sent(nav, t)[0]["seq"], n)
            result(nav, n, now=t+1)
            t += 2
        t = block(nav, grid, t+1)
        self.assertEqual(nav.request["kind"], "stuck")
        self.assertEqual(sent(nav, t), [])

    def test_progress_resets_the_streak(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        result(nav, 1, now=t+1)
        far = Pose(-2.0, 0, 0)
        feed(nav, grid, far, t+2)
        feed(nav, grid, Pose(-0.5, 0, 0), t+3)  # >= 1 m beyond where the reverse ended
        self.assertEqual(nav.reverse_streak, 0)

    def test_progress_message_reports_reversing_and_stop_clears(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        progress = [m for m in nav.messages(t+1, int((t+1)*1000)) if m["type"] == "progress"][0]
        self.assertEqual(progress["state"], "reversing")
        self.assertEqual(decode(encode(progress))["state"], "reversing")
        nav.receive({"v": 1, "type": "stop"}, t+2, 0)
        self.assertEqual(sent(nav, t+3), [])
        self.assertEqual(nav.state, "idle")

    def test_no_stale_reverse_datagram_after_failed_or_timeout(self):
        nav, grid = dead_end()
        t = block(nav, grid)
        result(nav, 1, "failed", 0.0, now=t+1, reason="x")
        self.assertIsNone(nav.reverse)
        for k in (2, 4, 6):
            self.assertEqual(sent(nav, t+k), [])
        nav, grid = dead_end()
        t = block(nav, grid)
        feed(nav, grid, nav.pose, t+21)
        self.assertEqual(nav.request["kind"], "stuck")
        self.assertIsNone(nav.reverse)
        for k in (22, 24, 26):
            self.assertEqual(sent(nav, t+k), [])
            feed(nav, grid, nav.pose, t+k)
            self.assertNotEqual(nav.state, "reversing")


if __name__ == "__main__":
    unittest.main()
