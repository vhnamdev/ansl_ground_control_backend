# Ported from multi_agent_ugv/ugv_ws/src/ugv_coordinator/test/test_cmd_load.py, copied 2026-11-30; imports retargeted to orgcs_coordinator.ugv_nlu.
"""A command model that cannot be loaded (missing openvino, bad path) must not take the coordinator down: the node
logs it and runs without the model (seen on the vehicle 2026-11-16: ros2 run used a python without openvino)."""
import unittest

from orgcs_coordinator.ugv_nlu.cmd_model import try_load


class TryLoad(unittest.TestCase):
    def test_empty_path_is_off(self):
        self.assertIsNone(try_load('', print))

    def test_failure_is_logged_and_none(self):
        logged = []
        self.assertIsNone(try_load('/nonexistent/model', logged.append))
        self.assertEqual(len(logged), 1)
        self.assertIn('/nonexistent/model', logged[0])


if __name__ == '__main__':
    unittest.main()
