import time
import unittest

import numpy as np

from local_map_core import OOD, decode_odom, encode_odom, pos_var_from_cov, HDR, MAX_DATAGRAM, Grid, handle_reset_datagram, decode_datagram, encode_datagram, pose_datagram


def room(half=5.0, z=0.5, step=0.05):
    s = np.arange(-half, half + 1e-6, step)
    c = np.full_like(s, half)
    xy = np.concatenate([np.stack([s, c], 1), np.stack([s, -c], 1), np.stack([c, s], 1), np.stack([-c, s], 1)])
    return np.column_stack([xy, np.full(len(xy), z)]).astype(np.float32)


class OdomT(unittest.TestCase):
    def test_roundtrip_layout(self):
        b = encode_odom(1234567890123, 7, (1, 2, 3), (1, 0, 0, 0), (.1, .2, .3), 0.5, 100)
        self.assertEqual(len(b), 64)
        self.assertEqual(b[:4], b"OOD1")
        self.assertEqual(b[12], 7)
        self.assertEqual(b[13:16], b"\0\0\0")
        d = decode_odom(b)
        self.assertEqual((d["stamp_us"], d["reset"], d["pos"], d["quat"]), (1234567890123, 7, (1, 2, 3), (1, 0, 0, 0)))
        self.assertAlmostEqual(d["vel"][2], 0.3, 5)
        self.assertEqual(d["quality"], 100.0)

    def test_pos_var(self):
        self.assertTrue(np.isnan(pos_var_from_cov([0.0] * 36)))
        self.assertTrue(np.isnan(pos_var_from_cov([])))
        c = [0.0] * 36
        c[0], c[7], c[14] = 1, 2, 3
        self.assertEqual(pos_var_from_cov(c), 2.0)


class T(unittest.TestCase):
    def scanned(self, n=10):
        g = Grid()
        for _ in range(n):
            g.integrate(room(), (0.0, 0.0, 0.0, 0.0))
        return g

    def cell(self, g, x, y):
        return g.classify()[int((y - g.oy) / g.res), int((x - g.ox) / g.res)]

    def test_room(self):
        g = self.scanned()
        self.assertEqual(self.cell(g, 5.0, 0.0), 2)
        self.assertEqual(self.cell(g, 0.0, -5.0), 2)
        self.assertEqual(self.cell(g, 0.0, 0.0), 1)
        self.assertEqual(self.cell(g, 2.0, 3.0), 1)
        self.assertEqual(self.cell(g, 7.0, 0.0), 0)

    def test_band_excludes_ground(self):
        g = Grid()
        g.integrate(room(z=-1.2), (0, 0, 0, 0))   # deeper than the ground band: ignored
        self.assertEqual(int((g.classify() > 0).sum()), 0)

    def test_isolated_speck_reads_free(self):
        g = Grid()
        for _ in range(10):
            g.integrate(room(), (0, 0, 0, 0))
            g.integrate(np.array([[2.0, 2.0, 0.5]], np.float32), (0, 0, 0, 0))
        self.assertEqual(self.cell(g, 2.0, 2.0), 1)   # lone speck
        self.assertEqual(self.cell(g, 5.0, 0.0), 2)   # wall kept

    def test_ground_clears_but_never_walls(self):
        g = Grid()
        for _ in range(10):
            g.integrate(room(z=-0.5), (0, 0, 0, 0))   # open field: only ground returns
        c = g.classify()
        self.assertEqual(int((c == 2).sum()), 0)
        self.assertEqual(self.cell(g, 2.0, 3.0), 1)
        self.assertEqual(self.cell(g, 4.9, 0.0), 1)
        for _ in range(10):
            g.integrate(room(half=3.0), (0, 0, 0, 0))   # a real wall inside still wins
        self.assertEqual(self.cell(g, 3.0, 0.0), 2)

    def test_roundtrip_and_pose_only(self):
        g = self.scanned()
        d = decode_datagram(encode_datagram(g, 7, (1.5, -2.0, 0.5)))
        self.assertEqual((d["seq"], d["res"]), (7, np.float32(0.1)))
        self.assertAlmostEqual(d["pose"][1], -2.0)
        self.assertEqual(d["cells"].shape, (d["h"], d["w"]))
        cx, cy = int((5.0 - d["ox"]) / d["res"]), int((0 - d["oy"]) / d["res"])
        self.assertIn(2, d["cells"][cy, cx - 1:cx + 2])  # wall on a cell edge
        self.assertEqual(d["cells"][int(-d["oy"] / d["res"]), int(-d["ox"] / d["res"])], 1)
        b = pose_datagram(3, 0.1, -1.0, -2.0, (1.0, 2.0, 0.3))
        self.assertEqual(len(b), 40)
        d = decode_datagram(b)
        self.assertEqual((d["w"], d["h"], d["cells"], d["seq"]), (0, 0, None, 3))

    def test_size_limit_downsamples(self):
        g = Grid()
        rng = np.random.default_rng(0)
        g.logodds[:] = rng.choice([-3.0, 3.0, 0.0], g.logodds.shape).astype(np.float32)  # incompressible
        b = encode_datagram(g, 1, (0, 0, 0))
        self.assertLessEqual(len(b), MAX_DATAGRAM)
        d = decode_datagram(b)
        self.assertGreater(d["res"], 0.1)
        self.assertIn(2, d["cells"])

    def test_empty_grid(self):
        # A just-reset grid is an 11x11 unknown window around the robot, not 2000x2000 cells.
        d = decode_datagram(encode_datagram(Grid(), 1, (1.0, -2.0, 0)))
        self.assertEqual((d["w"], d["h"]), (11, 11))
        self.assertFalse(d["cells"].any())
        self.assertTrue(d["ox"] <= 1.0 < d["ox"] + 11 * d["res"] and d["oy"] <= -2.0 < d["oy"] + 11 * d["res"])

    def test_reset_datagram(self):
        g = self.scanned()
        version = g.version
        before = g.logodds.copy()
        for data in (b"", b"OLM", b"OLMR\x00", b"OLMR\n", b"olmr", b"OOD1"):
            self.assertFalse(handle_reset_datagram(g, data))
            self.assertEqual(g.version, version)
            np.testing.assert_array_equal(g.logodds, before)
        self.assertTrue(handle_reset_datagram(g, b"OLMR"))
        self.assertEqual(g.version, version + 1)
        self.assertFalse(g.logodds.any())
        d = decode_datagram(encode_datagram(g, 8, (1, 2, 0.5)))
        self.assertEqual((d["seq"], d["pose"]), (8, (1, 2, 0.5)))
        self.assertGreater(d["w"], 0)
        self.assertFalse(d["cells"].any())
        g.integrate(room(), (0, 0, 0, 0))
        self.assertTrue(g.classify().any())

    def test_timing(self):
        g = Grid()
        rng = np.random.default_rng(1)
        a = rng.uniform(0, 2 * np.pi, 20000)
        r = rng.uniform(0.5, 25, 20000)
        pts = np.column_stack([r * np.cos(a), r * np.sin(a), rng.uniform(-0.3, 1.0, 20000)]).astype(np.float32)
        g.integrate(pts, (0, 0, 0, 0))
        t = time.perf_counter()
        for _ in range(10):
            used = g.integrate(pts, (0, 0, 0, 0))
        ms = (time.perf_counter() - t) * 100
        t = time.perf_counter()
        encode_datagram(g, 1, (0, 0, 0))
        print("\nintegrate: %d pts (25 m rays, worst case) %.1f ms/scan; encode %.1f ms"
              % (used, ms, (time.perf_counter() - t) * 1000))
        self.assertLess(ms, 50)


if __name__ == "__main__":
    unittest.main()


class Extrapolate(unittest.TestCase):
    def test_linear_and_limits(self):
        from local_map_core import extrapolate_pose
        prev, last = (10.0, (0.0, 0.0, 0.0)), (10.1, (0.1, 0.0, 0.0))   # 1 m/s along x
        self.assertAlmostEqual(extrapolate_pose(prev, last, 0.05)[0], 0.15, places=6)
        self.assertIsNone(extrapolate_pose(prev, last, 0.3))                 # stalled SLAM: send nothing
        self.assertEqual(extrapolate_pose(None, last, 0.05), (0.1, 0.0, 0.0))  # one sample: hold
        self.assertEqual(extrapolate_pose((9.0, (5, 5, 5)), last, 0.05), (0.1, 0.0, 0.0))  # old prev: hold
        self.assertIsNone(extrapolate_pose(prev, None, 0.0))
