"""Full explore + return in a complete synthetic lab room (the recorded fixtures only hold a partial map)."""
import json
import os
import sys
import unittest

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from core.grid import Grid, Pose  # noqa: E402
from sim import episode  # noqa: E402


def room(seed=4):
    """9 x 7 m room, 0.1 m cells: walls, two desks, scattered chair legs. 1 = free, 2 = occupied."""
    rng = np.random.default_rng(seed)
    w, h, res = 110, 90, 0.1
    c = np.full((h, w), 2, np.uint8)
    c[10:80, 10:100] = 1  # interior 9 x 7 m, origin at (0, 0) -> interior x 1..10, y 1..8
    c[55:62, 30:55] = 2   # desk 2.5 x 0.7 m
    c[20:27, 65:90] = 2   # desk
    for _ in range(12):   # chair legs, kept off the start area
        i, j = rng.integers(14, 96), rng.integers(14, 76)
        if not (abs(i - 20) < 8 and abs(j - 40) < 8):
            c[j, i] = 2
    return Grid(c, res, 0.0, 0.0)


class SyntheticRoom(unittest.TestCase):
    def test_legacy_explore_returns_or_requests_help_in_clutter(self):
        start = Pose(2.0, 4.0, 0.0)  # facing +x, open room ahead
        m = episode(room(), start, 900)
        print("SYNTHETIC", json.dumps(m, sort_keys=True), flush=True)
        self.assertIn(m["state"], ("holding", "waiting"), m)
        if m["state"] == "holding":
            self.assertGreaterEqual(m["coverage_pct"], 80, m)
            self.assertLessEqual(m["home_error_m"], 0.4, m)
        else:
            self.assertEqual(m["request"], "stuck")
            self.assertEqual(m["recoveries"], 3)  # bounded legacy recovery; no assumed escape in clutter
        self.assertGreater(m["coverage_pct"], m["initial_coverage_pct"], m)
        self.assertLessEqual(m["max_speed_mps"], 0.25)
        self.assertLessEqual(m["max_curvature"], 1 / 0.9 + 1e-9)


if __name__ == "__main__":
    unittest.main()
