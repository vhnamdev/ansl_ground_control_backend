"""decide requests carry the robot's gaps and map; precise gap goto (0.2 m, 'close' fallback)."""
import unittest

from core.contract import decode, encode
from core.grid import Pose
from core.navigation import Navigator
from sim import DeterministicExecutor, doorway, task
from tests.test_mission_mode import ready as mission_ready
from tests.test_navigation import feed, ready


def request(**extra):
    return {"v": 1, "type": "request", "request_id": "r", "task_id": "t", "kind": "decide", "reason": "x",
            "pose": {"x": 0, "y": 0, "yaw": 0}, "options": [], **extra}


GAP = {"id": "g1", "x": 1.0, "y": 2.0, "width_m": 0.5, "dist_m": 2.0, "reason": "unexplored"}
MAP = {"free_m2": 1.0, "frontier_m": 0.5, "min_x": 0, "min_y": 0, "max_x": 1, "max_y": 1}


class GapRequest(unittest.TestCase):
    def test_doorway_decide_has_gap_then_goto_explore_home(self):
        r = doorway(quiet=True)
        self.assertNotIn("failed", r)
        first = r["requests"][0]
        self.assertEqual(first["kind"], "decide")
        self.assertEqual(len(first["gaps"]), 1)
        self.assertTrue(first["gaps"][0]["reason"])
        self.assertIn("free_m2", first["map"])
        self.assertEqual([m["kind"] for m in r["requests"]], ["decide", "done", "decide", "done"])
        self.assertLessEqual(r["home_error_m"], 0.4)

    def test_contract(self):
        decode(encode(request(gaps=[GAP], map=MAP)))
        decode(encode(request()))
        for bad in (dict(gaps=[GAP]*9), dict(gaps=[{**GAP, "x": "1"}]), dict(gaps=[{**GAP, "id": "g"*17}]),
                    dict(gaps=[{**GAP, "reason": ""}]), dict(gaps=[{**GAP, "dist_m": float("nan")}]),
                    dict(map={**MAP, "free_m2": "a"})):
            with self.assertRaises(ValueError, msg=bad):
                encode(request(**bad))

    def stalled(self, distance, mission=False):
        if mission:
            nav, grid = mission_ready()
            nav.receive(task("goto", goal={"x": distance, "y": 0, "tol_m": 0.2}), 0, 0)
        else:
            nav, grid = ready("goto", goal=(distance, 0))
        pose = Pose(0, 0, 0)
        for i in range(14):  # 7 s stalled
            feed(nav, grid, pose, i*0.5)
        return nav

    def test_close_goto_finishes(self):
        for mission in (False, True):
            nav = self.stalled(0.35, mission)
            self.assertEqual(nav.request["kind"], "done", mission)
            self.assertIn("close", nav.request["reason"])

    def test_mission_close_waits_five_seconds(self):
        nav, grid = mission_ready()
        nav.receive(task("goto", goal={"x": 0.45, "y": 0, "tol_m": 0.2}), 0, 0)
        for t in (0, 1, 2, 3, 4, 4.9):
            feed(nav, grid, Pose(0, 0, 0), t)
            self.assertIsNone(nav.request, t)
        feed(nav, grid, Pose(0, 0, 0), 5.1)
        self.assertEqual(nav.request["kind"], "done")

    def test_far_stall_is_not_done(self):
        nav = self.stalled(0.7)
        self.assertNotEqual(nav.request and nav.request["kind"], "done")

    def test_return_home_keeps_old_tolerance(self):
        nav, grid = ready("explore")
        nav.receive(task("return_home"), 0, 0)
        feed(nav, grid, Pose(0.3, 0, 0), 0.1)
        self.assertEqual(nav.request["kind"], "done")

    def empty_nav(self, executor=None):
        nav, grid = ready("explore", executor=executor) if executor else ready("explore")
        nav.empty_count = 4
        return nav, grid

    def test_inline_decide_has_gaps(self):
        nav, grid = self.empty_nav()
        nav._compute_path = staticmethod(lambda *a, **k: (None, None, True))
        feed(nav, grid, Pose(0, 0, 0), 0)
        self.assertEqual(nav.request["kind"], "decide")
        self.assertIn("gaps", nav.request)
        self.assertIn("map", nav.request)

    def test_gap_failure_still_asks_without_gaps(self):
        nav, grid = self.empty_nav()
        nav._compute_path = staticmethod(lambda *a, **k: (None, None, True))
        nav._decide_payload = staticmethod(lambda *a: 1/0)
        with self.assertLogs("core.navigation", "WARNING"):
            feed(nav, grid, Pose(0, 0, 0), 0)
        self.assertEqual(nav.request["kind"], "decide")
        self.assertNotIn("gaps", nav.request)

    def test_expiry_decide_has_no_gaps(self):
        nav, grid = ready("explore")
        nav.task.update({"max_time_s": 1})
        feed(nav, grid, Pose(0, 0, 0), 1.1)
        self.assertEqual(nav.request["kind"], "decide")
        self.assertNotIn("gaps", nav.request)

    def test_stale_gap_job_is_dropped(self):
        ex = DeterministicExecutor()
        nav, grid = self.empty_nav(ex)
        results = [(None, None, True)]
        real = nav._compute_path
        nav._compute_path = lambda *a, **k: results[0] if results else real(*a, **k)
        feed(nav, grid, Pose(0, 0, 0), 0)      # submits the plan
        ex.run_pending()
        feed(nav, grid, Pose(0, 0, 0), 0.1)    # empty -> submits gap job
        self.assertIsNotNone(nav.gap_job)
        results.clear()                         # a real target appears
        ex.run_pending()                        # job done
        nav.retry_at = -1
        for t in (0.3, 0.4, 0.5):
            feed(nav, grid, Pose(0, 0, 0), t)
            ex.run_pending()
        self.assertIsNone(nav.gap_job)
        self.assertIsNone(nav.request)


if __name__ == "__main__":
    unittest.main()
