import os
import sys
import time
import unittest

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from core.gaps import find_gaps, map_summary  # noqa: E402
from core.grid import Grid, Pose, decode_olm2  # noqa: E402

FIXTURES = os.path.join(os.path.dirname(os.path.abspath(__file__)), "fixtures")
RES = 0.1


def room(openings=()):
    """6 x 5 m free interior (0.1 m cells) in a 2-cell wall, unknown outside. openings: (side, centre_m, width_m)."""
    c = np.zeros((56, 66), np.uint8)  # 0 unknown
    c[1:55, 1:65] = 2
    c[3:53, 3:63] = 1
    for side, centre, width in openings:
        a, b = int(round((centre - width / 2) / RES)), int(round((centre + width / 2) / RES))
        if side == "top":  # y max wall
            c[53:55, 3 + a:3 + b] = 1
        else:  # right, x max wall
            c[3 + a:3 + b, 63:65] = 1
    return Grid(np.pad(c, 10), RES, -1.0, -1.0)  # unknown margin, world coordinates unchanged


class Gaps(unittest.TestCase):
    pose = Pose(3.0, 2.5, 0.0)

    def test_one_doorway(self):
        g = find_gaps(room([("top", 3.0, 0.8)]), self.pose)
        self.assertEqual(len(g), 1)
        self.assertAlmostEqual(g[0].width_m, 0.8, delta=0.1)
        self.assertLess(np.hypot(g[0].x - 3.3, g[0].y - 5.45), 0.15)  # doorway x centre, outer wall row
        self.assertEqual((g[0].id, g[0].reason), ("g1", "unexplored"))

    def test_closed_room_and_crack(self):
        self.assertEqual(find_gaps(room(), self.pose), [])
        self.assertEqual(find_gaps(room([("top", 3.0, 0.2)]), self.pose), [])

    def test_limit_order_reasons(self):
        g = find_gaps(room([("top", 0.4 + 0.9 * k, 0.5) for k in range(6)] +
                           [("right", 0.4 + 0.9 * k, 0.5) for k in range(6)]), self.pose,
                      reasons=lambda xy: "no_route")
        self.assertEqual([x.id for x in g], [f"g{i}" for i in range(1, 9)])
        d = [x.dist_m for x in g]
        self.assertEqual(d, sorted(d))
        self.assertEqual({x.reason for x in g}, {"no_route"})

    def test_fixtures_fast(self):
        for name in sorted(os.listdir(FIXTURES)):
            with open(os.path.join(FIXTURES, name), "rb") as f:
                fr = decode_olm2(f.read())
            t = time.perf_counter()
            g = find_gaps(fr.grid, fr.pose)
            self.assertLess(time.perf_counter() - t, 0.2, name)
            self.assertLessEqual(len(g), 8)
            self.assertTrue(all(x.width_m >= 0.3 - 1e-9 for x in g), name)
            # no returned gap may border only a small enclosed unknown pocket
            from core.gaps import _open_unknown, _shift_or
            open_u = _shift_or(_open_unknown(fr.grid))
            for x in g:
                i, j = fr.grid.cell(x.x, x.y)
                self.assertTrue(open_u[j, i], (name, x))
            print("FIXTURE", name, len(find_gaps(fr.grid, fr.pose, limit=999)), "gaps uncapped", flush=True)

    def test_window_edge_is_not_unknown(self):
        self.assertEqual(find_gaps(Grid(np.ones((60, 60), np.uint8), RES, 0, 0), self.pose), [])
        c = np.zeros((60, 60), np.uint8)
        c[1:-1, 1:-1] = 1
        self.assertEqual(find_gaps(Grid(c, RES, 0, 0), self.pose), [])

    def test_small_hole_is_not_a_gap(self):
        c = np.ones((80, 80), np.uint8)
        c[38:41, 38:41] = 0  # 0.3 x 0.3 m
        self.assertEqual(find_gaps(Grid(c, RES, 0, 0), Pose(1, 1, 0)), [])
        c[30:50, 30:50] = 0  # 2 x 2 m enclosed unknown is a real unexplored place
        self.assertEqual(len(find_gaps(Grid(c, RES, 0, 0), Pose(1, 1, 0))), 1)

    def test_summary(self):
        s = map_summary(room())
        self.assertAlmostEqual(s["free_m2"], 30, delta=1.5)
        self.assertEqual(s["frontier_m"], 0)
        self.assertEqual(set(s), {"free_m2", "frontier_m", "min_x", "min_y", "max_x", "max_y"})
        self.assertGreater(map_summary(room([("top", 3.0, 0.8)]))["frontier_m"], 0.5)


if __name__ == "__main__":
    unittest.main()
