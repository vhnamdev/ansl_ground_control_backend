"""Regression 2026-12-05: real lab start poses (one parked ~5 mm from a chair leg) must leave forward."""
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from core.grid import decode_olm2  # noqa: E402
from core.navigation import Navigator  # noqa: E402

FIXTURES = os.path.join(os.path.dirname(os.path.abspath(__file__)), "fixtures")


class LiveStart(unittest.TestCase):
    def test_both_robots_start_driving_from_their_real_parking_pose(self):
        # b: after a NUC reboot, unknown blind-spot cells inside the body footprint.
        for robot in ("201", "202", "201-b", "202-b"):
            with self.subTest(robot=robot):
                name = f"live-olm2-ugv-{robot[:3]}-20261205{'b' if robot.endswith('-b') else ''}.bin"
                with open(os.path.join(FIXTURES, name), "rb") as f:
                    frame = decode_olm2(f.read())
                pose = frame.pose
                nav = Navigator(explore_mode="guided", carrot=False, link_loss_s=15.0, synchronous=True)
                nav.update_pose(pose, 0)
                nav.update_map(frame, 0)
                nav.receive({"v": 1, "type": "task", "task_id": "t", "kind": "explore", "speed_mps": 0.25,
                             "expires_unix_ms": 10**13, "sector": {"x": pose.x, "y": pose.y, "yaw": pose.yaw}}, 0, 0)
                requests = []
                for k in range(20):
                    t = k * 0.05
                    nav.update_pose(pose, t)
                    nav.update_map(frame, t)
                    nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(t * 1000)}, t, int(t * 1000))
                    cmd = nav.tick(t, int(t * 1000))
                    requests += [m["kind"] for m in nav.messages(t, int(t * 1000)) if m["type"] == "request"]
                self.assertEqual(requests, [])
                self.assertEqual(nav.state, "driving")
                self.assertAlmostEqual(cmd.speed, 0.25)

    def test_mission_mode_preserves_parked_departure_on_recorded_maps(self):
        for name in sorted(os.listdir(FIXTURES)):
            if not name.endswith(".bin"):
                continue
            with self.subTest(map=name):
                with open(os.path.join(FIXTURES, name), "rb") as f:
                    frame = decode_olm2(f.read())
                nav = Navigator(synchronous=True)
                nav.update_pose(frame.pose, 0)
                nav.update_map(frame, 0)
                nav.receive({"v": 1, "type": "task", "task_id": "start", "kind": "explore",
                             "speed_mps": .25, "expires_unix_ms": 10**13}, 0, 0)
                self.assertFalse(nav.tick(0, 0).valid)
                self.assertIsNotNone(nav.mission)
                self.assertEqual(nav.carrot_mode, "straight")
                self.assertIsNone(nav.request)
                nav.close()


if __name__ == "__main__":
    unittest.main()
