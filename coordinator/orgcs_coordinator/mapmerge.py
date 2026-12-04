"""Merge two robots' 2D occupancy grids (each in its own SLAM frame) by matching where their walls coincide.

Grid cells: 0 unknown, 1 free, 2 occupied; row 0 sits at origin_y and rows grow +y, (origin_x, origin_y) is the
map-frame lower-left corner of cell (0, 0). The result T is robot B's map frame expressed in robot A's map frame:
p_A = R(yaw) * p_B + (x, y).

Pipeline: fit wall outline segments -> vote for rigid placements from matching line directions and offsets ->
coarse then fine point-to-point ICP + a +-1 cell, +-1 deg polish -> exact score/overlap and ambiguity checks.
FFT grid correlation supplies fallback candidates if the vectors do not pass the score/overlap thresholds.
Pure numpy (scipy is not importable by both interpreters this repo runs under).
"""
import base64
import math
import zlib
from concurrent.futures import ThreadPoolExecutor
from typing import NamedTuple

import numpy as np

SCORE_MIN = 0.6            # accepted needs score >= SCORE_MIN and overlap >= OVERLAP_MIN
OVERLAP_MIN = 0.1
AMBIG_RATIO = 0.95         # a distinct candidate scoring >= this share of the best makes the result ambiguous
AMBIG_DIST_M = 1.0         # ...distinct = further apart than this (at the map centre) or than AMBIG_YAW
AMBIG_YAW = math.radians(8)
SLIDE_RATIO = 0.88         # ...i.e. keeps this share of the best fraction
SLIDE_M = 2.0              # a placement shifted this far that fits as well means the geometry cannot pin it down
MIN_RES = 0.1              # never work finer than this: robots send 0.05 m maps that only cost time
COARSE_M = 0.4             # pyramid level used for the FFT search
BLUR_M = 0.5               # gaussian sigma of A's occupied field at that level
ROT_STEP = math.radians(2.0)
PEAKS_PER_ROT = 3
TOP_K = 10                 # candidates refined after the global search
HINT_XY_M = 1.0            # refine_only search window around the hint
HINT_YAW = math.radians(10)
MIN_OCC_PTS = 30           # fewer occupied cells in the overlap than this -> no evidence
ICP_MAX_PTS = 6000
MAX_CELLS = 4_000_000      # per input map
MAX_MERGED_CELLS = 16_000_000
MAX_RES = 5.0
MAX_BODY = 24 * 1024 * 1024
LAMBDA_OCC_ON_FREE = 0.3
LAMBDA_FREE_ON_OCC = 0.3
SAMPLE_STRIDE = 3          # known / free area statistics are sampled every n-th cell
WORKERS = 8
SEG_MIN_M = 0.4
SEG_LINE_M = 0.12          # outline fit tolerance (also accommodates raster stair steps)
SEG_GAP_M = 0.35           # split a fitted line at missing stretches larger than this
SEG_MAX = 100              # bound clutter and the cost of pair matching


class Grid(NamedTuple):
    res: float
    ox: float
    oy: float
    cells: np.ndarray      # (height, width) uint8


# ------------------------------------------------------------------ small geometry helpers
def wrap(a):
    return (a + math.pi) % (2 * math.pi) - math.pi


def apply(T, pts):
    c, s = math.cos(T[2]), math.sin(T[2])
    return np.stack([c * pts[:, 0] - s * pts[:, 1] + T[0], s * pts[:, 0] + c * pts[:, 1] + T[1]], 1)


def invert(T):
    c, s = math.cos(T[2]), math.sin(T[2])
    return (-(c * T[0] + s * T[1]), s * T[0] - c * T[1], wrap(-T[2]))


def compose(T1, T2):
    """T1 after T2."""
    c, s = math.cos(T1[2]), math.sin(T1[2])
    return (c * T2[0] - s * T2[1] + T1[0], s * T2[0] + c * T2[1] + T1[1], wrap(T1[2] + T2[2]))


def _fast_len(n):
    while True:
        k = n
        for p in (2, 3, 5):
            while k % p == 0:
                k //= p
        if k == 1:
            return n
        n += 1


# ------------------------------------------------------------------ grid I/O and preparation
def pack_cells(cells):
    return base64.b64encode(zlib.compress(np.ascontiguousarray(cells, np.uint8).tobytes(), 6)).decode()


def unpack_cells(b64, n):
    try:
        d = zlib.decompressobj()
        raw = d.decompress(base64.b64decode(b64, validate=True), n + 1)
    except zlib.error as exc:
        raise ValueError('cells_zlib_b64 is not valid zlib data: %s' % exc)
    if len(raw) != n or d.unconsumed_tail:
        raise ValueError('cells length does not match width*height')
    a = np.frombuffer(raw, np.uint8)
    if a.max(initial=0) > 2:
        raise ValueError('cells must be 0 (unknown), 1 (free) or 2 (occupied)')
    return a


def _num(v, name):
    if isinstance(v, bool) or not isinstance(v, (int, float)) or not math.isfinite(v):
        raise ValueError('%s must be a finite number' % name)
    return float(v)


def _pose(p, name):
    if not isinstance(p, dict):
        raise ValueError('%s must be an object with x_m, y_m, yaw_rad' % name)
    return tuple(_num(p.get(k), '%s.%s' % (name, k)) for k in ('x_m', 'y_m', 'yaw_rad'))


def parse_map(m):
    """Validate one request map -> (robot_id, Grid, pose)."""
    if not isinstance(m, dict):
        raise ValueError('each map must be an object')
    rid = m.get('robot_id')
    if not isinstance(rid, str) or not rid:
        raise ValueError('robot_id must be a non-empty string')
    res = _num(m.get('resolution_m'), 'resolution_m')
    if not 0 < res <= MAX_RES:
        raise ValueError('resolution_m out of range')
    ox, oy = _num(m.get('origin_x_m'), 'origin_x_m'), _num(m.get('origin_y_m'), 'origin_y_m')
    w, h = m.get('width'), m.get('height')
    if any(isinstance(v, bool) or not isinstance(v, int) or v < 1 for v in (w, h)):
        raise ValueError('width and height must be positive integers')
    if w * h > MAX_CELLS:
        raise ValueError('width*height exceeds %d cells' % MAX_CELLS)
    z = m.get('cells_zlib_b64')
    if not isinstance(z, str):
        raise ValueError('cells_zlib_b64 must be a string')
    pose = _pose(m.get('pose') if m.get('pose') is not None else dict(x_m=0, y_m=0, yaw_rad=0), 'pose')
    return rid, Grid(res, ox, oy, unpack_cells(z, w * h).reshape(h, w)), pose


def resample(g, r):
    """Same origin, resolution r. Coarser targets take the max (occupied wins); finer ones repeat cells."""
    if abs(g.res - r) < 1e-9:
        return g
    h, w = g.cells.shape
    k = int(round(r / g.res))
    if k >= 2 and abs(k * g.res - r) < 1e-6:
        hh, ww = -(-h // k), -(-w // k)
        pad = np.zeros((hh * k, ww * k), np.uint8)
        pad[:h, :w] = g.cells
        return Grid(r, g.ox, g.oy, pad.reshape(hh, k, ww, k).max((1, 3)))
    nh, nw = max(1, int(math.ceil(h * g.res / r - 1e-9))), max(1, int(math.ceil(w * g.res / r - 1e-9)))
    iy = np.minimum(((np.arange(nh) + .5) * r / g.res).astype(int), h - 1)
    ix = np.minimum(((np.arange(nw) + .5) * r / g.res).astype(int), w - 1)
    return Grid(r, g.ox, g.oy, g.cells[np.ix_(iy, ix)])


def crop(g, margin=2):
    """Shrink to the bounding box of the known cells (+margin), keeping the grid alignment."""
    ys, xs = np.nonzero(g.cells)
    if not len(ys):
        raise ValueError('map has no known cells')
    y0, y1 = max(0, ys.min() - margin), ys.max() + 1 + margin
    x0, x1 = max(0, xs.min() - margin), xs.max() + 1 + margin
    return Grid(g.res, g.ox + x0 * g.res, g.oy + y0 * g.res, np.ascontiguousarray(g.cells[y0:y1, x0:x1]))


def _dilate3(m):
    p = np.pad(m, 1)
    out = np.zeros_like(m)
    h, w = m.shape
    for dy in range(3):
        for dx in range(3):
            out |= p[dy:dy + h, dx:dx + w]
    return out


def _centers(g, mask, stride=1):
    ys, xs = np.nonzero(mask[::stride, ::stride])
    return np.stack([g.ox + (xs * stride + .5) * g.res, g.oy + (ys * stride + .5) * g.res], 1)


# ------------------------------------------------------------------ wall vectors
def extract_segments(grid):
    """Fit (x0, y0, x1, y1) wall outlines in metres in the grid's own frame.

    A deterministic Hough consensus finds lines despite gaps and isolated returns; total least squares fits
    their direction, then projection gaps split disjoint walls. Only occupied cells adjacent to free space
    participate (unknown borders are not walls). Removing consensus points updates the accumulator in place.
    """
    pts = _centers(grid, (grid.cells == 2) & _dilate3(grid.cells == 1))
    if len(pts) < 5:
        return []
    pts = pts[::max(1, int(math.ceil(len(pts) / 16000)))]
    origin = pts.mean(0)
    p = pts - origin
    angles = np.arange(180) * math.pi / 180
    normals = np.stack([np.cos(angles), np.sin(angles)], 1)
    step = max(grid.res, 0.08)
    tol = max(SEG_LINE_M, grid.res * 0.75)
    radius = int(math.ceil(np.hypot(*p.T).max() / step)) + 2
    bins = 2 * radius + 1
    # Explicit arithmetic avoids dispatching small products to threaded BLAS.
    rho = np.rint((p[:, 0, None] * normals[:, 0] + p[:, 1, None] * normals[:, 1]) / step).astype(np.int32) + radius
    indices = rho + np.arange(180) * bins
    votes = np.bincount(indices.ravel(), minlength=180 * bins)
    active = np.ones(len(p), bool)
    segments = []
    for _ in range(SEG_MAX * 3):
        peak = int(votes.argmax())
        if votes[peak] < 5:
            break
        k, r = divmod(peak, bins)
        n = normals[k]
        sel = active & (np.abs(p[:, 0] * n[0] + p[:, 1] * n[1] - (r - radius) * step) <= tol)
        ids = np.flatnonzero(sel)
        if len(ids) < 5:
            votes[peak] = 0
            continue
        q = p[ids]
        for _ in range(2):
            center = q.mean(0)
            _, eig = np.linalg.eigh((q - center).T @ (q - center))
            direction = eig[:, -1]
            n = np.array([-direction[1], direction[0]])
            keep = np.abs((q - center) @ n) <= tol
            q = q[keep]
            ids = ids[keep]
        along = (q - center) @ direction
        order = np.argsort(along)
        groups = np.split(order, np.flatnonzero(np.diff(along[order]) > max(SEG_GAP_M, 1.8 * grid.res)) + 1)
        for group in groups:
            if len(group) < 5:
                continue
            part = q[group]
            mid = part.mean(0)
            _, eig = np.linalg.eigh((part - mid).T @ (part - mid))
            d = eig[:, -1]
            u = (part - mid) @ d
            length = float(u.max() - u.min())
            if length + 1e-9 < SEG_MIN_M or len(part) * grid.res < 0.5 * length:
                continue
            ends = mid + np.array([u.min(), u.max()])[:, None] * d + origin
            segments.append(tuple(float(v) for v in ends.ravel()))
        # Leave neighbouring corner cells for the perpendicular wall's endpoints.
        ids = ids[np.abs((p[ids] - center) @ n) <= max(0.06, grid.res * 0.65)]
        active[ids] = False
        votes -= np.bincount(indices[ids].ravel(), minlength=len(votes))
        votes[peak] = 0
    segments.sort(key=lambda s: -math.hypot(s[2] - s[0], s[3] - s[1]))
    return segments[:SEG_MAX]


def align_segments(segs_a, segs_b, top_k=48):
    """Return [(T, votes)] from line directions and two nonparallel line offsets.

    Length-compatible pairs vote in a circular 2-degree yaw histogram (including pi flips). For each leading
    yaw, intersections of two matched normal-offset equations vote in 30 cm translation bins. Finite segment
    overlap verifies the peaks, and least squares refines their perpendicular distances. No grids are used here.
    """
    if len(segs_a) < 2 or len(segs_b) < 2:
        return []

    def geometry(segs):
        ends = np.asarray(segs, dtype=float).reshape(-1, 2, 2)
        delta = ends[:, 1] - ends[:, 0]
        length = np.hypot(*delta.T)
        good = length >= SEG_MIN_M - 1e-9
        delta, length, ends = delta[good], length[good], ends[good]
        return ends.mean(1), length, np.arctan2(delta[:, 1], delta[:, 0])

    ma, la, aa = geometry(segs_a)
    mb, lb, ab = geometry(segs_b)
    ia, ib = np.nonzero(np.minimum(la[:, None], lb) >= .4 * np.maximum(la[:, None], lb))
    if len(ia) < 2:
        return []
    delta = (aa[ia] - ab[ib]) % math.pi
    weight = np.minimum(la[ia], lb[ib])
    yaws = np.concatenate([delta, delta + math.pi])
    hist = np.bincount(np.rint(yaws / ROT_STEP).astype(int) % 180, weights=np.tile(weight, 2), minlength=180)
    rotations = []
    for _ in range(8):
        k = int(hist.argmax())
        if hist[k] <= 0:
            break
        th = k * ROT_STEP
        close = np.abs(wrap(yaws - th)) <= math.radians(3)
        th = wrap(th + float(np.average(wrap(yaws[close] - th), weights=np.tile(weight, 2)[close])))
        rotations.append(th)
        hist[(k + np.arange(-4, 5)) % 180] = 0

    na = np.stack([-np.sin(aa), np.cos(aa)], 1)
    da = np.stack([np.cos(aa), np.sin(aa)], 1)
    candidates = []
    for theta in rotations:
        angle_error = .5 * np.abs(wrap(2 * (delta - theta)))
        pairs = np.flatnonzero(angle_error < math.radians(6))
        # Bound the quadratic pair-of-pairs step; long common walls carry the most reliable directions.
        pairs = pairs[np.argsort(-weight[pairs])[:400]]
        ai, bi = ia[pairs], ib[pairs]
        if len(ai) < 2:
            continue
        rb = apply((0, 0, theta), mb)
        n = na[ai]
        shift = ma[ai] - rb[bi]
        off = (n * shift).sum(1)
        j, k = np.triu_indices(len(ai), 1)
        det = n[j, 0] * n[k, 1] - n[j, 1] * n[k, 0]
        good = (np.abs(det) > .35) & (ai[j] != ai[k]) & (bi[j] != bi[k])
        j, k, det = j[good], k[good], det[good]
        tx = (off[j] * n[k, 1] - n[j, 1] * off[k]) / det
        ty = (n[j, 0] * off[k] - off[j] * n[k, 0]) / det
        xy = np.stack([tx, ty], 1)
        finite = np.ones(len(xy), bool)
        for idx in (j, k):
            tangent = np.abs(((xy - shift[idx]) * da[ai[idx]]).sum(1))
            finite &= tangent <= (la[ai[idx]] + lb[bi[idx]]) / 2 + .3
        # Midpoints also seed parallel-only scenes, whose ambiguity is decided by the grid checks.
        xy = np.concatenate([xy[finite], shift])
        _, inv = np.unique(np.rint(xy / .3).astype(np.int64), axis=0, return_inverse=True)
        counts = np.bincount(inv)
        starts = [xy[inv == idx].mean(0) for idx in np.argsort(-counts)[:30]]
        for t in starts:
            th = theta
            for _ in range(3):
                rb = apply((0, 0, th), mb)
                diff = ma[ai] - rb[bi] - t
                perp = np.abs((diff * n).sum(1))
                tang = np.abs((diff * da[ai]).sum(1))
                overlap = np.minimum(np.minimum(la[ai], lb[bi]), (la[ai] + lb[bi]) / 2 - tang)
                values = np.minimum(overlap, 3.0) * np.exp(-.5 * (perp / .15) ** 2)
                values[(perp > .3) | (overlap < .25)] = 0
                # One-to-one consensus prevents multiple fragments voting for the same wall.
                selected, used_a, used_b = [], set(), set()
                for idx in np.argsort(-values):
                    if values[idx] <= 0:
                        break
                    if ai[idx] not in used_a and bi[idx] not in used_b:
                        selected.append(idx)
                        used_a.add(ai[idx])
                        used_b.add(bi[idx])
                if len(selected) < 2:
                    break
                idx = np.asarray(selected)
                w = values[idx]
                th = wrap(th + float(np.average(.5 * wrap(2 * (delta[pairs[idx]] - th)), weights=w)))
                rb = apply((0, 0, th), mb)
                normals = n[idx]
                rhs = ((ma[ai[idx]] - rb[bi[idx]]) * normals).sum(1)
                system = normals * np.sqrt(w[:, None])
                _, singular, axes = np.linalg.svd(system, full_matrices=False)
                if singular[-1] < .1 * singular[0]:
                    # Noisy parallel walls must not manufacture a tangent constraint. Keep the
                    # midpoint seed along that axis and fit only the observed perpendicular offset.
                    axis = axes[0]
                    projection = normals @ axis
                    t = t + axis * np.sum(w * projection * (rhs - normals @ t)) / np.sum(w * projection ** 2)
                else:
                    t = np.linalg.lstsq(system, rhs * np.sqrt(w), rcond=None)[0]
            if len(selected) >= 2:
                candidates.append((float(values[selected].sum()), (float(t[0]), float(t[1]), th), len(selected)))
    candidates.sort(key=lambda q: -q[0])
    picked = []
    cb = mb.mean(0)
    for _, T, votes in candidates:
        pc = apply(T, cb[None])[0]
        if all(np.linalg.norm(pc - apply(q, cb[None])[0]) > .5 or abs(wrap(T[2] - q[2])) > math.radians(4) for q, _ in picked):
            picked.append((T, votes))
        if len(picked) >= top_k:
            break
    return picked


class Prep:
    """Per-map arrays reused by every candidate evaluation."""

    def __init__(self, g):
        self.g = g
        c = g.cells
        self.occ, self.known = c == 2, c > 0
        self.near = _dilate3(self.occ)
        self.nknown = int(self.known.sum())
        self.pts = _centers(g, self.occ)
        if len(self.pts) < MIN_OCC_PTS:
            raise ValueError('map has too few occupied cells (%d) to be matched' % len(self.pts))
        self.icp_pts = self.pts[::max(1, len(self.pts) // ICP_MAX_PTS)]
        self.centroid = self.pts.mean(0)
        self.known_s = _centers(g, self.known, SAMPLE_STRIDE)
        # free cells with no occupied neighbour: where the other map's wall must not appear
        self.deep_s = _centers(g, (c == 1) & ~self.near, SAMPLE_STRIDE)

    def look(self, arr, pts):
        g = self.g
        ix = np.floor((pts[:, 0] - g.ox) / g.res).astype(np.int64)
        iy = np.floor((pts[:, 1] - g.oy) / g.res).astype(np.int64)
        ok = (ix >= 0) & (ix < arr.shape[1]) & (iy >= 0) & (iy < arr.shape[0])
        out = np.zeros(len(pts), bool)
        out[ok] = arr[iy[ok], ix[ok]]
        return out


# ------------------------------------------------------------------ scoring
def _hits(a, b, T):
    """(B occ in A's known area, of which near A occ) for T mapping B into A."""
    p = apply(T, b.pts)
    near = a.look(a.near, p)
    inside = near | a.look(a.known, p)
    return int(inside.sum()), int((inside & near).sum())


def score_T(a, b, T):
    """-> (score, overlap). Score = mean over both maps of the occupied cells in the overlap that land within one cell
    of the other map's occupied cells, times (1 - contradictions: one map's clearly free cells on the other's walls)."""
    nb, hb = _hits(a, b, T)
    na, ha = _hits(b, a, invert(T))
    ov = min(1.0, a.look(a.known, apply(T, b.known_s)).sum() * SAMPLE_STRIDE ** 2 / max(1, min(a.nknown, b.nknown)))
    if nb < MIN_OCC_PTS or na < MIN_OCC_PTS:
        return 0.0, float(ov)
    s = .5 * (hb / nb + ha / na)
    bad = a.look(a.occ, apply(T, b.deep_s)).sum() + b.look(b.occ, apply(invert(T), a.deep_s)).sum()
    return float(s * (1 - min(1.0, bad * SAMPLE_STRIDE ** 2 / (nb + na)))), float(ov)


def _frac(a, b, T):
    nb, hb = _hits(a, b, T)
    na, ha = _hits(b, a, invert(T))
    return .5 * (hb / nb + ha / na) if nb >= MIN_OCC_PTS and na >= MIN_OCC_PTS else 0.0


def _slides(a, b, T):
    """Shifting B by SLIDE_M in some direction barely hurts the fit -> that direction is not constrained (corridor)."""
    base = _frac(a, b, T)
    for k in range(8):
        d = k * math.pi / 4
        if _frac(a, b, (T[0] + SLIDE_M * math.cos(d), T[1] + SLIDE_M * math.sin(d), T[2])) >= SLIDE_RATIO * base:
            return math.degrees(d)
    return None


def _polish(a, b, T):
    """Best of +-1 cell, +-1 deg around T by absolute occupied hits (rotation about B's centroid)."""
    r = a.g.res
    pc = apply(T, b.centroid[None])[0]
    best, bt = -1, T
    for dth in (-math.radians(1), 0.0, math.radians(1)):
        c, s = math.cos(dth), math.sin(dth)
        base = (c * (T[0] - pc[0]) - s * (T[1] - pc[1]) + pc[0], s * (T[0] - pc[0]) + c * (T[1] - pc[1]) + pc[1], wrap(T[2] + dth))
        for dx in (-r, 0, r):
            for dy in (-r, 0, r):
                t = (base[0] + dx, base[1] + dy, base[2])
                v = _hits(a, b, t)[1] + _hits(b, a, invert(t))[1]
                if v > best:
                    best, bt = v, t
    return bt


# ------------------------------------------------------------------ ICP
def _nn_field(occ, radius):
    """Flat index of the nearest occupied cell within `radius` cells, or -1, for every cell."""
    h, w = occ.shape
    p = np.pad(occ, radius)
    best = np.full((h, w), -1, np.int64)
    base = np.arange(h * w, dtype=np.int64).reshape(h, w)
    offs = sorted(((dy, dx) for dy in range(-radius, radius + 1) for dx in range(-radius, radius + 1)
                   if dy * dy + dx * dx <= radius * radius), key=lambda o: o[0] ** 2 + o[1] ** 2)
    for dy, dx in offs:
        m = p[radius + dy:radius + dy + h, radius + dx:radius + dx + w] & (best < 0)
        best[m] = base[m] + dy * w + dx
    return best


class _Level(NamedTuple):
    ox: float
    oy: float
    res: float
    nn: np.ndarray


def _icp(pts, lv, T, gate, iters):
    h, w = lv.nn.shape
    for _ in range(iters):
        q = apply(T, pts)
        ix = np.floor((q[:, 0] - lv.ox) / lv.res).astype(np.int64)
        iy = np.floor((q[:, 1] - lv.oy) / lv.res).astype(np.int64)
        ok = (ix >= 0) & (ix < w) & (iy >= 0) & (iy < h)
        nn = np.full(len(q), -1, np.int64)
        nn[ok] = lv.nn[iy[ok], ix[ok]]
        ok = nn >= 0
        m = np.stack([lv.ox + (nn[ok] % w + .5) * lv.res, lv.oy + (nn[ok] // w + .5) * lv.res], 1)
        d = np.hypot(*(q[ok] - m).T)
        keep = d <= min(gate, np.quantile(d, .85)) if len(d) else d
        if keep.sum() < MIN_OCC_PTS:
            break
        qk, mk = q[ok][keep], m[keep]
        qm, mm = qk.mean(0), mk.mean(0)
        qc, mc = qk - qm, mk - mm
        dth = math.atan2((qc[:, 0] * mc[:, 1] - qc[:, 1] * mc[:, 0]).sum(), (qc * mc).sum())
        c, s = math.cos(dth), math.sin(dth)
        t = (mm[0] - (c * qm[0] - s * qm[1]), mm[1] - (s * qm[0] + c * qm[1]), dth)
        T = compose(t, T)
        if abs(dth) < 1e-4 and math.hypot(t[0], t[1]) < 1e-3:
            break
    return T


# ------------------------------------------------------------------ global / hinted FFT search
def _coarse(g, f):
    h, w = g.cells.shape
    hh, ww = -(-h // f), -(-w // f)
    pad = np.zeros((hh * f, ww * f), np.uint8)
    pad[:h, :w] = g.cells
    blk = pad.reshape(hh, f, ww, f)
    return (blk == 2).any((1, 3)).astype(np.float32), (blk == 1).all((1, 3)).astype(np.float32)


def _search(a, b, thetas, hint=None):
    """Candidates [(corr, T)] from FFT correlation of B (rotated by each theta) against A on the coarse level."""
    f = max(1, int(round(COARSE_M / a.g.res)))
    cs = f * a.g.res
    a_occ, a_free = _coarse(a.g, f)
    _, b_free = _coarse(b.g, f)
    ha, wa = a_occ.shape
    cb = b.centroid
    bh, bw = b.g.cells.shape
    corners = np.array([[b.g.ox, b.g.oy], [b.g.ox + bw * b.g.res, b.g.oy], [b.g.ox, b.g.oy + bh * b.g.res],
                        [b.g.ox + bw * b.g.res, b.g.oy + bh * b.g.res]])
    rmax = float(np.hypot(*(corners - cb).T).max())
    hb = int(math.ceil(2 * rmax / cs)) + 2
    ny, nx = _fast_len(ha + hb), _fast_len(wa + hb)
    sig = BLUR_M
    fy, fx = np.fft.fftfreq(ny, cs)[:, None], np.fft.rfftfreq(nx, cs)[None, :]
    blur = np.exp(-2 * math.pi ** 2 * sig ** 2 * (fx ** 2 + fy ** 2)).astype(np.float32)
    f_raw = np.fft.rfft2(a_occ, (ny, nx))
    f_occ = f_raw * blur
    g1 = f_occ - LAMBDA_OCC_ON_FREE * np.fft.rfft2(a_free, (ny, nx))
    g2 = -LAMBDA_FREE_ON_OCC * f_raw
    qc = -rmax + (np.arange(hb) + .5) * cs
    qx, qy = np.meshgrid(qc, qc)
    bfh, bfw = b_free.shape
    dp = b.pts - cb
    win = int(round(1.5 / cs))

    def one(th):
        c, s = math.cos(th), math.sin(th)
        ix = np.floor((c * dp[:, 0] - s * dp[:, 1] + rmax) / cs).astype(np.int64)
        iy = np.floor((s * dp[:, 0] + c * dp[:, 1] + rmax) / cs).astype(np.int64)
        occ = np.minimum(np.bincount(iy * hb + ix, minlength=hb * hb), 1).reshape(hb, hb).astype(np.float32)
        jx = np.floor(((c * qx + s * qy + cb[0]) - b.g.ox) / cs).astype(np.int64)
        jy = np.floor(((-s * qx + c * qy + cb[1]) - b.g.oy) / cs).astype(np.int64)
        ok = (jx >= 0) & (jx < bfw) & (jy >= 0) & (jy < bfh)
        fr = np.zeros((hb, hb), np.float32)
        fr[ok] = b_free[jy[ok], jx[ok]]
        corr = np.fft.irfft2(g1 * np.conj(np.fft.rfft2(occ, (ny, nx))) + g2 * np.conj(np.fft.rfft2(fr, (ny, nx))), (ny, nx))
        out = []
        if hint is not None:     # only the window around where the hint puts B's centroid
            t = (c * cb[0] - s * cb[1] + hint[0], s * cb[0] + c * cb[1] + hint[1])
            # centroid of B sits at q=0 -> image index rmax/cs; t'=(oA + d*cs + rmax) so d = (t - oA - rmax)/cs
            ey, ex = int(round((t[1] - a.g.oy - rmax) / cs)), int(round((t[0] - a.g.ox - rmax) / cs))
            w = int(HINT_XY_M / cs) + 1
            rows, cols = np.arange(ey - w, ey + w + 1) % ny, np.arange(ex - w, ex + w + 1) % nx
            sub = corr[np.ix_(rows, cols)]
            k = np.unravel_index(sub.argmax(), sub.shape)
            out.append((float(sub[k]), th, a.g.ox + (ex - w + k[1]) * cs + rmax, a.g.oy + (ey - w + k[0]) * cs + rmax))
            return out
        for _ in range(PEAKS_PER_ROT):
            k = int(corr.argmax())
            iy_, ix_ = divmod(k, nx)
            v = float(corr[iy_, ix_])
            dy_, dx_ = (iy_ if iy_ < ha else iy_ - ny), (ix_ if ix_ < wa else ix_ - nx)
            out.append((v, th, a.g.ox + dx_ * cs + rmax, a.g.oy + dy_ * cs + rmax))
            corr[max(0, iy_ - win):iy_ + win + 1, max(0, ix_ - win):ix_ + win + 1] = -1e9
            if iy_ - win < 0:
                corr[ny + iy_ - win:, max(0, ix_ - win):ix_ + win + 1] = -1e9
            if ix_ - win < 0:
                corr[:, nx + ix_ - win:] = -1e9
        return out

    with ThreadPoolExecutor(WORKERS) as ex:
        res = [p for r in ex.map(one, thetas) for p in r]
    res.sort(key=lambda p: -p[0])
    picked = []
    for v, th, tx, ty in res:       # NMS on (B-centroid position in A, yaw)
        if all(math.hypot(tx - p[2], ty - p[3]) > 1.5 or abs(wrap(th - p[1])) > math.radians(6) for p in picked):
            picked.append((v, th, tx, ty))
        if len(picked) >= TOP_K:
            break
    out = []
    for v, th, tx, ty in picked:   # centroid position -> origin translation
        c, s = math.cos(th), math.sin(th)
        out.append((v, (tx - (c * cb[0] - s * cb[1]), ty - (s * cb[0] + c * cb[1]), wrap(th))))
    return out


# ------------------------------------------------------------------ alignment driver
def align(a, b, hint=None, refine_only=False):
    """a, b: Prep. -> dict(T, score, overlap, accepted, message, segments)."""
    segs_a, segs_b = extract_segments(a.g), extract_segments(b.g)
    f = max(1, int(round(COARSE_M / a.g.res)))
    ac, _ = _coarse(a.g, f)
    lv_c = _Level(a.g.ox, a.g.oy, f * a.g.res, _nn_field(ac > 0, 4))
    lv_f = _Level(a.g.ox, a.g.oy, a.g.res, _nn_field(a.occ, 4))
    scored = []

    def evaluate(starts, method):
        for start, votes in starts:
            T = _icp(b.icp_pts, lv_c, start, 1.0, 12)
            T = _icp(b.icp_pts, lv_f, T, .4, 15)
            T = _icp(b.icp_pts, lv_f, T, .25, 10)
            T = _polish(a, b, T)
            s, ov = score_T(a, b, T)
            rank = s * min(1.0, ov / OVERLAP_MIN)
            if method == 'vector':
                # ICP can drift along long walls; never discard a better verified vector placement.
                ss, so = score_T(a, b, start)
                sr = ss * min(1.0, so / OVERLAP_MIN)
                if sr > rank:
                    T, s, ov, rank = start, ss, so, sr
            pc = apply(T, b.centroid[None])[0]
            q = (rank, T, (s, ov), pc, method, votes)
            duplicate = next((i for i, old in enumerate(scored) if math.hypot(*(pc - old[3])) <= .5
                              and abs(wrap(T[2] - old[1][2])) <= math.radians(3)), None)
            if duplicate is None:
                scored.append(q)
            elif rank > scored[duplicate][0]:
                scored[duplicate] = q

    if refine_only and hint is not None:
        thetas = [hint[2] + d for d in np.arange(-HINT_YAW, HINT_YAW + 1e-9, ROT_STEP)]
        evaluate([(hint, 0)] + [(T, 0) for _, T in _search(a, b, thetas, hint)], 'hint')
    else:
        starts = align_segments(segs_a, segs_b)
        # Two lines determine a pose, but a third match provides consensus on maps with many walls.
        starts = [(T, v) for T, v in starts if v >= min(3, len(segs_a), len(segs_b))]
        # Score every vector peak before spending ICP work on the strongest grid-supported placements.
        def seed_rank(candidate):
            s, ov = score_T(a, b, candidate[0])
            return -s * min(1.0, ov / OVERLAP_MIN)

        starts.sort(key=seed_rank)
        evaluate(starts[:TOP_K], 'vector')
        if hint is not None:
            evaluate([(hint, 0)], 'hint')
        if not any(q[2][0] >= SCORE_MIN and q[2][1] >= OVERLAP_MIN for q in scored):
            evaluate([(T, 0) for _, T in _search(a, b, np.arange(0, 2 * math.pi, ROT_STEP))], 'grid fallback')
    scored.sort(key=lambda q: -q[0])
    rank, T, (s, ov), pc, method, votes = scored[0]
    run = next((q for q in scored[1:] if math.hypot(*(pc - q[3])) > AMBIG_DIST_M or abs(wrap(T[2] - q[1][2])) > AMBIG_YAW), None)
    msg = 'ok'
    ok = s >= SCORE_MIN and ov >= OVERLAP_MIN
    if ov < OVERLAP_MIN:
        msg = 'no overlap: the maps share too little known area (%.2f)' % ov
    elif s < SCORE_MIN:
        msg = 'no match: walls do not agree well enough (score %.2f)' % s
    elif run is not None and run[2][0] >= SCORE_MIN and run[0] >= AMBIG_RATIO * rank:
        ok = False
        msg = ('ambiguous: a different placement (%.1f m, %.0f deg away) scores %.2f vs %.2f; '
               'symmetric corridor or repeated structure' % (math.hypot(*(pc - run[3])), math.degrees(abs(wrap(T[2] - run[1][2]))), run[2][0], s))
    if ok and msg == 'ok' and (d := _slides(a, b, T)) is not None:
        ok = False
        msg = 'ambiguous: a %.1f m shift along %.0f deg fits as well; symmetric corridor or featureless overlap' % (SLIDE_M, d)
    detail = '%s: %d segment matches, ' % (method, votes) if method == 'vector' else method + ': '
    return dict(T=T, score=s, overlap=ov, accepted=ok, message=detail + msg,
                segments=dict(a=[list(s) for s in segs_a], b=[list(s) for s in segs_b]))


# ------------------------------------------------------------------ merged grid
def merge_grids(a, b, T, r):
    """Union of a and b (b placed by T) in a's frame at resolution r; occupied > free > unknown."""
    bh, bw = b.cells.shape
    ah, aw = a.cells.shape
    cs = np.array([[b.ox, b.oy], [b.ox + bw * r, b.oy], [b.ox, b.oy + bh * r], [b.ox + bw * r, b.oy + bh * r]])
    cs = apply(T, cs)
    x0, y0 = min(a.ox, cs[:, 0].min()), min(a.oy, cs[:, 1].min())
    x1, y1 = max(a.ox + aw * r, cs[:, 0].max()), max(a.oy + ah * r, cs[:, 1].max())
    kx, ky = int(math.ceil((a.ox - x0) / r - 1e-9)), int(math.ceil((a.oy - y0) / r - 1e-9))
    ox, oy = a.ox - kx * r, a.oy - ky * r
    w, h = int(math.ceil((x1 - ox) / r - 1e-9)), int(math.ceil((y1 - oy) / r - 1e-9))
    if w * h > MAX_MERGED_CELLS:
        raise ValueError('merged map would exceed %d cells (maps too far apart?)' % MAX_MERGED_CELLS)
    out = np.zeros((h, w), np.uint8)
    out[ky:ky + ah, kx:kx + aw] = a.cells
    Ti = invert(T)
    xs = ox + (np.arange(w) + .5) * r
    for y in range(0, h, 256):     # gather B's cells under every merged cell (hole-free under rotation)
        yy = oy + (np.arange(y, min(h, y + 256)) + .5) * r
        gx, gy = np.meshgrid(xs, yy)
        p = apply(Ti, np.stack([gx.ravel(), gy.ravel()], 1))
        ix, iy = np.floor((p[:, 0] - b.ox) / r).astype(np.int64), np.floor((p[:, 1] - b.oy) / r).astype(np.int64)
        ok = (ix >= 0) & (ix < bw) & (iy >= 0) & (iy < bh)
        v = np.zeros(len(p), np.uint8)
        v[ok] = b.cells[iy[ok], ix[ok]]
        blk = out[y:y + len(yy)]
        np.maximum(blk, v.reshape(blk.shape), out=blk)
    q = apply(T, _centers(b, b.cells == 2))     # walls also scattered forward so thin ones never alias away
    ix, iy = np.floor((q[:, 0] - ox) / r).astype(np.int64), np.floor((q[:, 1] - oy) / r).astype(np.int64)
    ok = (ix >= 0) & (ix < w) & (iy >= 0) & (iy < h)
    out[iy[ok], ix[ok]] = 2
    return Grid(r, ox, oy, out)


def merge_maps(ga, gb, hint=None, refine_only=False):
    """Grids in, result dict out (T, score, overlap, accepted, message, merged Grid, res)."""
    r = max(min(ga.res, gb.res), MIN_RES)
    a, b = crop(resample(ga, r)), crop(resample(gb, r))
    res = align(Prep(a), Prep(b), hint, refine_only)
    res['merged'] = merge_grids(a, b, res['T'], r)
    return res


# ------------------------------------------------------------------ JSON request/response (no HTTP here)
def _tf(T):
    return dict(x_m=T[0], y_m=T[1], yaw_rad=T[2])


def handle(req):
    """POST /v2/mapmerge body -> response dict. ValueError/TypeError mean a bad request."""
    if not isinstance(req, dict):
        raise ValueError('body must be an object')
    maps = req.get('maps')
    if not isinstance(maps, list) or len(maps) != 2:
        raise ValueError('maps must be a list of exactly 2 maps')
    (ida, ga, pa), (idb, gb, pb) = parse_map(maps[0]), parse_map(maps[1])
    if ida == idb:
        raise ValueError('the two maps must belong to different robots')
    hint = req.get('hint')
    hint = _pose(hint, 'hint') if hint is not None else None
    ro = req.get('refine_only', False)
    if not isinstance(ro, bool):
        raise ValueError('refine_only must be a boolean')
    out = merge_maps(ga, gb, hint, ro)
    T, g = out['T'], out['merged']
    pb_a = compose(T, pb)
    return dict(transform=_tf(T), score=out['score'], overlap=out['overlap'], accepted=out['accepted'], message=out['message'],
                segments=out['segments'],
                merged=dict(resolution_m=g.res, origin_x_m=g.ox, origin_y_m=g.oy, width=g.cells.shape[1], height=g.cells.shape[0],
                            cells_zlib_b64=pack_cells(g.cells)),
                robots=[dict(robot_id=ida, transform=_tf((0.0, 0.0, 0.0)), pose=_tf(pa)),
                        dict(robot_id=idb, transform=_tf(T), pose=_tf(pb_a))])
