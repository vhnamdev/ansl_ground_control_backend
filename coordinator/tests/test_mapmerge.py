"""Map merge: synthetic building, ray-cast submaps in rotated/translated frames, recovery accuracy, ambiguity, HTTP."""
import json
import math
from pathlib import Path
import time
import unittest
from unittest.mock import patch

import numpy as np

from orgcs_coordinator import mapmerge as mm
from tests.v2_rig import Server

RES = 0.1


# ------------------------------------------------------------------ synthetic world
def _rect(t, x0, y0, x1, y1, v=True):
    t[int(round(y0 / RES)):int(round(y1 / RES)), int(round(x0 / RES)):int(round(x1 / RES))] = v


def building(seed, w=120.0, h=80.0):
    """Rooms off a main corridor, doors at irregular spots, clutter, a few diagonal walls and pillars."""
    rng = np.random.default_rng(seed)
    t = np.zeros((int(h / RES), int(w / RES)), bool)
    t[:2], t[-2:], t[:, :2], t[:, -2:] = True, True, True, True
    cy0, cy1 = 38.0, 42.0                                     # corridor
    for y0, y1, side in ((cy1 - .2, cy1, 1), (cy0, cy0 + .2, 0)):
        _rect(t, 0, y0, w, y1)
    x = 0.0
    while x < w - 8:                                          # irregular-width rooms on both sides
        x += rng.uniform(7, 13)
        for y0, y1 in ((2, cy0), (cy1, h - 2)):
            _rect(t, x, y0, x + .2, y1)
    xs = np.sort(rng.uniform(4, w - 4, 14))
    for x in xs:                                              # doors in the corridor walls
        d = rng.uniform(1.0, 1.6)
        _rect(t, x, cy1 - .2, x + d, cy1, False)
        d = rng.uniform(1.0, 1.6)
        _rect(t, x + rng.uniform(-3, 3), cy0, x + rng.uniform(-3, 3) + d, cy0 + .2, False)
    for _ in range(60):                                       # clutter
        x0, y0 = rng.uniform(3, w - 3), rng.uniform(3, h - 3)
        if cy0 - .5 < y0 < cy1 + .5:
            continue
        _rect(t, x0, y0, x0 + rng.uniform(.3, 1.0), y0 + rng.uniform(.3, 1.0))
    for _ in range(8):                                        # diagonal walls
        x0, y0, a, L = rng.uniform(5, w - 10), rng.uniform(5, h - 10), rng.uniform(.3, 1.2), rng.uniform(1.5, 3.5)
        for s in np.arange(0, L, .05):
            _rect(t, x0 + s * math.cos(a), y0 + s * math.sin(a), x0 + s * math.cos(a) + .15, y0 + s * math.sin(a) + .15)
    yy, xx = np.mgrid[:t.shape[0], :t.shape[1]] * RES
    for _ in range(10):                                       # pillars
        cx, cyy = rng.uniform(5, w - 5), rng.uniform(5, h - 5)
        t |= (xx - cx) ** 2 + (yy - cyy) ** 2 < .35 ** 2
    return t


def corridor(w=110.0, period=5.0):
    """Long periodic corridor: identical alcoves every `period` m, nothing to tell one from another."""
    t = np.zeros((int(10 / RES), int(w / RES)), bool)
    _rect(t, 0, 0, w, 10)
    _rect(t, 0, 4, w, 6, False)
    x = 1.0
    while x < w - 2:
        _rect(t, x, 3, x + 1.0, 4, False)
        _rect(t, x, 6, x + 1.0, 7, False)
        x += period
    return t


def scan(truth, poses, frame, rng, rng_max=14.0, nrays=720, res=RES):
    """Ray-cast a grid in `frame` (frame -> world = (x, y, yaw)) from poses given in that frame."""
    ang = np.linspace(0, 2 * math.pi, nrays, endpoint=False)
    d = np.arange(.05, rng_max, .05)
    free, occ = [], []
    for px, py, pyaw in poses:
        p = np.stack([px + d[None, :] * np.cos(ang)[:, None], py + d[None, :] * np.sin(ang)[:, None]], -1).reshape(-1, 2)
        w = mm.apply(frame, p)
        ix, iy = np.floor(w[:, 0] / RES).astype(int), np.floor(w[:, 1] / RES).astype(int)
        ok = (ix >= 0) & (ix < truth.shape[1]) & (iy >= 0) & (iy < truth.shape[0])
        hit = np.ones(len(p), bool)
        hit[ok] = truth[iy[ok], ix[ok]]
        hit = hit.reshape(nrays, -1)
        first = np.where(hit.any(1), hit.argmax(1), len(d))
        p = p.reshape(nrays, -1, 2)
        before = np.arange(len(d))[None, :] < first[:, None]
        free.append(p[before])
        r = np.nonzero(first < len(d))[0]
        occ.append(p[r, first[r]])
    free, occ = np.concatenate(free), np.concatenate(occ)
    allp = np.concatenate([free, occ])
    ox, oy = np.floor(allp.min(0) / res) * res - 5 * res
    w, h = int(np.ceil((allp[:, 0].max() - ox) / res)) + 5, int(np.ceil((allp[:, 1].max() - oy) / res)) + 5
    cells = np.zeros((h, w), np.uint8)
    for pts, v in ((free, 1), (occ, 2)):
        cells[np.floor((pts[:, 1] - oy) / res).astype(int), np.floor((pts[:, 0] - ox) / res).astype(int)] = v
    return mm.Grid(res, float(ox), float(oy), cells)


def noisy(g, rng, gaps=8, spurious=80):
    c = g.cells.copy()
    ys, xs = np.nonzero(c == 2)
    for k in rng.choice(len(ys), gaps, replace=False):        # missing wall chunks
        sel = (np.abs(ys - ys[k]) < 6) & (np.abs(xs - xs[k]) < 6)
        c[ys[sel], xs[sel]] = 1
    fy, fx = np.nonzero(c == 1)
    for k in rng.choice(len(fy), spurious, replace=False):    # spurious single cells in free space
        c[fy[k], fx[k]] = 2
    return mm.Grid(g.res, g.ox, g.oy, c)


def downsample(g, k):
    return mm.resample(g, g.res * k)


def case(seed, xa=(8, 60), xb=(42, 96), yaw=None, res_b=1):
    """-> (grid_a, grid_b, T_true). A is the world frame; B starts at its own origin = its first pose, rotated by yaw."""
    rng = np.random.default_rng(seed)
    truth = building(seed)
    ya = lambda x: 40.0 if x < 0 else 40.0
    pa = [(x, 40.0, 0) for x in np.arange(xa[0], xa[1], 4.0)] + [(xa[0] + 10, 52, 0), (xa[0] + 22, 25, 0), (xa[1] - 6, 55, 0)]
    pw = [(x, 40.0, 0) for x in np.arange(xb[0], xb[1], 4.0)] + [(xb[0] + 12, 26, 0), (xb[0] + 28, 54, 0), (xb[1] - 5, 28, 0)]
    yaw = rng.uniform(-math.pi, math.pi) if yaw is None else yaw
    T = (pw[0][0], pw[0][1], yaw)
    Ti = mm.invert(T)
    pb = [mm.apply(Ti, np.array([[x, y]]))[0].tolist() + [0] for x, y, _ in pw]
    ga = noisy(scan(truth, pa, (0, 0, 0), rng), rng)
    gb = noisy(scan(truth, pb, T, rng), rng)
    if res_b > 1:
        gb = downsample(gb, res_b)
    return ga, gb, T


def err(T, Tt):
    return math.hypot(T[0] - Tt[0], T[1] - Tt[1]), math.degrees(abs(mm.wrap(T[2] - Tt[2])))


def tf(T):
    return dict(x_m=T[0], y_m=T[1], yaw_rad=T[2])


class MapMerge(unittest.TestCase):
    def check(self, out, Tt, d=.15, a=2.0):
        e = err(out['T'], Tt)
        self.assertTrue(out['accepted'], out)
        self.assertLess(e[0], d, (e, out['score'], out['overlap']))
        self.assertLess(e[1], a, (e, out['score'], out['overlap']))

    def test_recovers_random_transforms(self):
        for seed in (1, 2, 3, 4):
            ga, gb, Tt = case(seed)
            out = mm.merge_maps(ga, gb)
            self.check(out, Tt)
            self.assertGreater(out['score'], .7)
            self.assertTrue(.1 < out['overlap'] < .8, out['overlap'])

    def test_merged_grid_covers_both_and_is_consistent(self):
        ga, gb, Tt = case(5)
        out = mm.merge_maps(ga, gb)
        g = out['merged']
        self.assertGreaterEqual((g.cells > 0).sum(), (ga.cells > 0).sum())
        self.assertTrue(((g.cells == 2).sum() >= (ga.cells == 2).sum()))
        # every occupied cell of A is still occupied in the merge
        ys, xs = np.nonzero(ga.cells == 2)
        iy = np.round((ga.oy - g.oy) / g.res).astype(int) + ys
        ix = np.round((ga.ox - g.ox) / g.res).astype(int) + xs
        self.assertTrue((g.cells[iy, ix] == 2).all())
        self.assertGreater((g.cells > 0).sum(), 1.2 * (ga.cells > 0).sum())

    def test_different_resolutions(self):
        ga, gb, Tt = case(6, res_b=2)
        self.assertAlmostEqual(gb.res, .2)
        self.check(mm.merge_maps(ga, gb), Tt, .25, 3.0)

    def test_no_overlap_rejected(self):
        for seed in (1, 2, 3, 4, 5):       # the second robot explored a different building altogether
            rng = np.random.default_rng(seed)
            ga, _, _ = case(seed)
            pb = [(x, 40.0, 0) for x in np.arange(10, 60, 4.0)] + [(22, 26, 0), (40, 54, 0)]
            gb = noisy(scan(building(seed + 100), pb, (0, 0, 0), rng), rng)
            out = mm.merge_maps(ga, gb)
            self.assertFalse(out['accepted'], (seed, out['score'], out['overlap']))
            self.assertNotEqual(out['message'], 'ok')
        ga, gb, _ = case(7, xa=(6, 34), xb=(86, 114))     # same building, 50 m apart
        out = mm.merge_maps(ga, gb)
        self.assertFalse(out['accepted'], out)

    def test_symmetric_corridor_is_ambiguous(self):
        rng = np.random.default_rng(0)
        t = corridor()
        ga = scan(t, [(x, 5.0, 0) for x in np.arange(6, 40, 5.0)], (0, 0, 0), rng, 9.0)
        T = (22.0, 5.0, 0.0)
        gb = scan(t, [mm.apply(mm.invert(T), np.array([[x, 5.0]]))[0].tolist() + [0] for x in np.arange(22, 56, 5.0)], T, rng, 9.0)
        out = mm.merge_maps(ga, gb)
        self.assertFalse(out['accepted'], out)
        self.assertIn('ambiguous', out['message'])

    def test_refine_only_from_perturbed_hint(self):
        ga, gb, Tt = case(8)
        hint = (Tt[0] + .6, Tt[1] - .5, Tt[2] + math.radians(5))
        out = mm.merge_maps(ga, gb, hint, True)
        self.check(out, Tt)
        # a hint is only a search window: refine_only without one falls back to the global search
        self.check(mm.merge_maps(ga, gb, None, True), Tt)

    def test_speed_60m_maps(self):
        ga, gb, Tt = case(9)
        self.assertGreater(ga.cells.shape[1] * RES, 55)
        t0 = time.time()
        out = mm.merge_maps(ga, gb)
        tg = time.time() - t0
        self.check(out, Tt)
        t0 = time.time()
        mm.merge_maps(ga, gb, Tt, True)
        tr = time.time() - t0
        print('mapmerge timing: global %.2fs refine %.2fs (%dx%d cells)' % (tg, tr, *ga.cells.shape[::-1]))
        self.assertLess(tg, 3.0)
        self.assertLess(tr, 0.3)


class MapSegments(unittest.TestCase):
    def test_rectangle_outline_segments(self):
        cells = np.zeros((62, 82), np.uint8)
        cells[1:-1, 1:-1] = 1
        cells[0, :], cells[-1, :], cells[:, 0], cells[:, -1] = 2, 2, 2, 2
        g = mm.Grid(RES, -2.0, 3.0, cells)
        segments = mm.extract_segments(g)
        expected = [[-1.95, 3.05, 6.15, 3.05], [-1.95, 9.15, 6.15, 9.15],
                    [-1.95, 3.05, -1.95, 9.15], [6.15, 3.05, 6.15, 9.15]]
        self.assertEqual(len(segments), 4, segments)
        for wall in expected:
            ends = np.array(wall).reshape(2, 2)
            distance = min(min(np.linalg.norm(np.array(s).reshape(2, 2) - ends, axis=1).max(),
                               np.linalg.norm(np.array(s).reshape(2, 2)[::-1] - ends, axis=1).max()) for s in segments)
            self.assertLessEqual(distance, .100001, (wall, segments))
        # An occupied/unknown border supplies no observed wall outline.
        cells[cells == 1] = 0
        self.assertEqual(mm.extract_segments(g), [])

    def test_align_segments_building_submaps(self):
        for seed in (1, 2, 4, 10):
            with self.subTest(seed=seed):
                ga, gb, truth = case(seed)
                candidates = mm.align_segments(mm.extract_segments(ga), mm.extract_segments(gb))
                self.assertTrue(candidates)
                self.assertTrue(any(err(T, truth)[0] < .2 and err(T, truth)[1] < 2.0 for T, _ in candidates),
                                (truth, candidates))
                self.assertTrue(all(votes >= 2 for _, votes in candidates))

    def test_align_segments_exact_and_reversed_endpoints(self):
        a = [[-2, 0, 4, 0], [4, 0, 4, 3], [1, 3, 4, 3], [-2, 1, -.5, 2]]
        truth = (-1.2, 2.3, -2.6)
        b = [mm.apply(mm.invert(truth), np.array(s).reshape(2, 2)[::-1]).ravel().tolist() for s in a]
        candidates = mm.align_segments(a, b)
        self.assertTrue(any(err(T, truth)[0] < 1e-6 and err(T, truth)[1] < 1e-6 for T, _ in candidates))
        self.assertEqual(mm.align_segments([], b), [])
        self.assertEqual(mm.align_segments(a, []), [])

    def test_extract_speed_700x600(self):
        ga, _, _ = case(9)
        cells = np.zeros((600, 700), np.uint8)
        h, w = min(600, ga.cells.shape[0]), min(700, ga.cells.shape[1])
        cells[:h, :w] = ga.cells[:h, :w]
        start = time.perf_counter()
        segments = mm.extract_segments(mm.Grid(RES, ga.ox, ga.oy, cells))
        elapsed = time.perf_counter() - start
        self.assertTrue(segments)
        self.assertLess(elapsed, .5)
        print('segment extraction timing: %.3fs (700x600 cells)' % elapsed)

    def test_grid_fallback_when_vectors_have_no_match(self):
        ga, gb, truth = case(2)
        for candidates in ([], [((150., 150., 0.), 3)]):
            with self.subTest(candidates=candidates), patch.object(mm, 'align_segments', return_value=candidates):
                out = mm.merge_maps(ga, gb)
                self.assertTrue(out['accepted'], out['message'])
                self.assertLess(err(out['T'], truth)[0], .15)
                self.assertLess(err(out['T'], truth)[1], 2.)
                self.assertIn('grid fallback:', out['message'])

    def test_real_lab_fixture_without_hint(self):
        with (Path(__file__).parent / 'fixtures' / 'lab-maps-20261204.json').open() as stream:
            fixture = json.load(stream)
        expected = fixture['expected']
        truth = tuple(expected[k] for k in ('x_m', 'y_m', 'yaw_rad'))
        start = time.perf_counter()
        with patch.object(mm, '_search', side_effect=AssertionError('fixture should use vector seeds')):
            out = mm.handle({'maps': fixture['maps']})
        elapsed = time.perf_counter() - start
        T = tuple(out['transform'][k] for k in ('x_m', 'y_m', 'yaw_rad'))
        print('lab fixture: T=(%.4f, %.4f, %.5f), score=%.4f overlap=%.4f time=%.3fs; %s' %
              (*T, out['score'], out['overlap'], elapsed, out['message']))
        self.assertTrue(out['accepted'], out['message'])
        self.assertLess(err(T, truth)[0], .15)
        self.assertLess(err(T, truth)[1], 3.0)
        self.assertIn('vector:', out['message'])
        self.assertEqual(set(out['segments']), {'a', 'b'})
        for label, wire in zip(('a', 'b'), fixture['maps']):
            g = mm.parse_map(wire)[1]
            self.assertTrue(out['segments'][label])
            for s in out['segments'][label]:
                self.assertEqual(len(s), 4)
                self.assertTrue(all(math.isfinite(v) for v in s))
                self.assertGreaterEqual(math.hypot(s[2] - s[0], s[3] - s[1]), mm.SEG_MIN_M - 1e-9)
                # Both exports remain in their source frame, including B.
                points = np.array(s).reshape(2, 2)
                self.assertTrue((points >= [g.ox - .1, g.oy - .1]).all())
                self.assertTrue((points <= [g.ox + g.res * g.cells.shape[1] + .1,
                                            g.oy + g.res * g.cells.shape[0] + .1]).all())


class MapMergeHttp(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.s = Server()

    @classmethod
    def tearDownClass(cls):
        cls.s.close()

    @staticmethod
    def wire(rid, g, pose=(0, 0, 0)):
        return dict(robot_id=rid, resolution_m=g.res, origin_x_m=g.ox, origin_y_m=g.oy, width=g.cells.shape[1],
                    height=g.cells.shape[0], cells_zlib_b64=mm.pack_cells(g.cells), pose=tf(pose))

    def test_round_trip(self):
        ga, gb, Tt = case(10)
        body = dict(maps=[self.wire('ugv-001', ga, (10, 40, 0)), self.wire('ugv-002', gb, (1, 2, .5))], hint=None, refine_only=False)
        code, r = self.s.post('/v2/mapmerge', body)
        self.assertEqual(code, 200, r)
        self.assertTrue(r['accepted'], r)
        T = (r['transform']['x_m'], r['transform']['y_m'], r['transform']['yaw_rad'])
        self.assertLess(err(T, Tt)[0], .15)
        self.assertLess(err(T, Tt)[1], 2.0)
        self.assertEqual([x['robot_id'] for x in r['robots']], ['ugv-001', 'ugv-002'])
        self.assertEqual(r['robots'][0]['transform'], tf((0, 0, 0)))
        self.assertEqual(r['robots'][0]['pose'], tf((10, 40, 0)))
        self.assertTrue(r['segments']['a'])
        self.assertTrue(r['segments']['b'])
        self.assertAlmostEqual(r['robots'][1]['pose']['x_m'], mm.compose(T, (1, 2, .5))[0])
        m = r['merged']
        cells = mm.unpack_cells(m['cells_zlib_b64'], m['width'] * m['height'])
        self.assertGreater((cells > 0).sum(), (ga.cells > 0).sum())
        code, r = self.s.post('/v2/mapmerge', dict(body, hint=tf(Tt), refine_only=True))
        self.assertEqual((code, r['accepted']), (200, True), r)

    def test_bad_input_is_400(self):
        ga, gb, _ = case(11, xa=(8, 30), xb=(42, 60))
        a, b = self.wire('a', ga), self.wire('b', gb)
        bad = [dict(maps=[a]), dict(maps=[a, b, b]), dict(maps='x'), dict(maps=[a, dict(b, robot_id='a')]),
               dict(maps=[a, dict(b, width=b['width'] + 1)]), dict(maps=[a, dict(b, resolution_m=float('nan'))]),
               dict(maps=[a, dict(b, resolution_m=0)]), dict(maps=[a, dict(b, width=3000, height=3000)]),
               dict(maps=[a, dict(b, cells_zlib_b64='!!!')]), dict(maps=[a, dict(b, origin_x_m='1')]),
               dict(maps=[a, b], hint=dict(x_m=1)), dict(maps=[a, b], refine_only='yes'),
               dict(maps=[a, dict(b, cells_zlib_b64=mm.pack_cells(np.full(b['width'] * b['height'], 7, np.uint8)))]), []]
        for body in bad:
            code, r = self.s.post('/v2/mapmerge', body)
            self.assertEqual(code, 400, (str(body)[:80], r))
            self.assertIn('error', r)
        self.assertEqual(self.s.post('/v2/mapmerge', None, raw=b'{nope')[0], 400)


if __name__ == '__main__':
    unittest.main()
