"""Pure-numpy 2D occupancy grid (log-odds) + OLM2 datagram encoder. numpy 1.21 / py3.10 safe."""
import struct
import zlib

import numpy as np

MAGIC = b"OLM2"
HDR = struct.Struct("<4sIfffIIfff")  # 40 bytes
MAX_DATAGRAM = 60000
RAY_STEP_M = 0.05


GROUND_DEPTH_M = 0.7      # ground band below band_min that clears rays

class Grid:
    def __init__(self, resolution=0.10, extent=200.0, band_min=-0.35, band_max=1.2,
                 min_range=0.3, max_range=25.0, max_points=3000,
                 l_hit=0.85, l_miss=0.4, l_clamp=4.0, seed=1):
        self.res = float(resolution)
        self.n = int(round(extent / self.res))
        self.ox = self.oy = -self.n * self.res / 2.0
        self.band_min, self.band_max = band_min, band_max
        self.min_range, self.max_range = min_range, max_range
        self.max_points = max_points
        self.l_hit, self.l_miss, self.l_clamp = l_hit, l_miss, l_clamp
        self.l_occ = float(np.log(0.65 / 0.35))
        self.logodds = np.zeros((self.n, self.n), np.float32)
        self.version = 0  # bumped by every integrate()
        self.rng = np.random.default_rng(seed)

    def reset(self):
        self.logodds[:] = 0
        self.version += 1

    def integrate(self, pts, pose):
        """pts: (N,>=3) world-frame xyz; pose: (x, y, z, yaw). Returns number of points used."""
        px, py, pz = pose[0], pose[1], pose[2]
        pts = np.asarray(pts, np.float32)[:, :3]
        dx, dy = pts[:, 0] - px, pts[:, 1] - py
        dz = pts[:, 2] - pz
        r = np.hypot(dx, dy)
        rng = (r >= self.min_range) & (r <= self.max_range) & np.isfinite(r) & np.isfinite(dz)
        ok = rng & (dz >= self.band_min) & (dz <= self.band_max)
        # Ground returns (just below the band) clear their ray but never mark a wall: outdoors the open
        # directions only return ground, and without this they stay unknown (= blocked for nav).
        # Deeper returns (drop-offs) are ignored so a ditch stays unknown.
        gnd = rng & (dz < self.band_min) & (dz >= self.band_min - GROUND_DEPTH_M)
        def cap(idx, k):   # walls keep their full budget; ground gets its own half budget
            return self.rng.choice(idx, k, replace=False) if len(idx) > k else idx
        sel = np.concatenate([cap(np.flatnonzero(ok), self.max_points), cap(np.flatnonzero(gnd), self.max_points // 2)])
        is_hit = ok[sel]
        dx, dy, r = dx[sel], dy[sel], r[sel]
        if len(r) == 0:
            return 0
        res, n = self.res, self.n
        # window around the robot, so scratch masks stay small
        rc = int(self.max_range / res) + 3
        cx0 = int((px - self.ox) / res)
        cy0 = int((py - self.oy) / res)
        x0, y0 = max(0, cx0 - rc), max(0, cy0 - rc)
        x1, y1 = min(n, cx0 + rc + 1), min(n, cy0 + rc + 1)
        if x1 <= x0 or y1 <= y0:
            return 0
        ux, uy = dx / r, dy / r
        steps = int(self.max_range / RAY_STEP_M) + 1
        t = np.arange(steps, dtype=np.float32) * RAY_STEP_M
        valid = t[None, :] < np.where(is_hit, r - res, r)[:, None]  # wall end cell excluded
        ix = ((px + ux[:, None] * t[None, :] - self.ox) / res).astype(np.int32)[valid]
        iy = ((py + uy[:, None] * t[None, :] - self.oy) / res).astype(np.int32)[valid]
        hx = ((px + dx[is_hit] - self.ox) / res).astype(np.int32)
        hy = ((py + dy[is_hit] - self.oy) / res).astype(np.int32)
        h, w = y1 - y0, x1 - x0
        miss = np.zeros((h, w), bool)
        hit = np.zeros((h, w), bool)
        m = (ix >= x0) & (ix < x1) & (iy >= y0) & (iy < y1)
        miss[iy[m] - y0, ix[m] - x0] = True
        m = (hx >= x0) & (hx < x1) & (hy >= y0) & (hy < y1)
        hit[hy[m] - y0, hx[m] - x0] = True
        win = self.logodds[y0:y1, x0:x1]
        win[miss & ~hit] -= self.l_miss
        win[hit] += self.l_hit
        np.clip(win, -self.l_clamp, self.l_clamp, out=win)
        self.version += 1
        return len(r)

    def classify(self):
        """uint8 map: 0 unknown, 1 free, 2 occupied."""
        m = np.zeros(self.logodds.shape, np.uint8)
        m[self.logodds < -self.l_occ] = 1
        occ = self.logodds > self.l_occ
        # Isolated single occupied cells (grass tufts, LiDAR speckle) read as free for planning; a real
        # obstacle almost always fills 2+ adjacent cells at 0.1 m. CA still sees every return.
        iy, ix = np.nonzero(occ)              # sparse: only the occupied cells are checked
        h, w = occ.shape
        nb = np.zeros(len(iy), np.int32)
        for dy in (-1, 0, 1):
            for dx in (-1, 0, 1):
                if dy or dx:
                    y, x = np.clip(iy + dy, 0, h - 1), np.clip(ix + dx, 0, w - 1)
                    nb += occ[y, x] & ((y != iy) | (x != ix))
        m[iy, ix] = np.where(nb > 0, 2, 1)
        return m


def handle_reset_datagram(grid, data):
    """Reset only the occupancy grid for an exact OLMR control datagram."""
    if data != b"OLMR":
        return False
    grid.reset()
    return True


def _downsample2(m):
    h, w = m.shape
    m = np.pad(m, ((0, h & 1), (0, w & 1)))
    b = m.reshape(m.shape[0] // 2, 2, m.shape[1] // 2, 2)
    occ = (b == 2).any(axis=(1, 3))
    free = (b == 1).any(axis=(1, 3))
    return np.where(occ, 2, np.where(free, 1, 0)).astype(np.uint8)


def pose_datagram(seq, res, ox, oy, pose2d):
    return HDR.pack(MAGIC, seq, res, ox, oy, 0, 0, *pose2d)


def encode_datagram(grid, seq, pose2d):
    """Full-grid datagram cropped to known cells; an empty grid (just reset) is an 11x11 unknown
    window around the robot, so the receiver replaces its old map without a huge frame."""
    m = grid.classify()
    known = m > 0
    rows, cols = np.flatnonzero(known.any(axis=1)), np.flatnonzero(known.any(axis=0))
    if len(rows) == 0:
        cx = min(max(int((pose2d[0] - grid.ox) / grid.res), 5), m.shape[1] - 6)
        cy = min(max(int((pose2d[1] - grid.oy) / grid.res), 5), m.shape[0] - 6)
        y0, y1, x0, x1 = cy - 5, cy + 6, cx - 5, cx + 6
    else:
        y0, y1 = max(0, rows[0] - 1), min(m.shape[0], rows[-1] + 2)
        x0, x1 = max(0, cols[0] - 1), min(m.shape[1], cols[-1] + 2)
    crop = np.ascontiguousarray(m[y0:y1, x0:x1])
    res, ox, oy = grid.res, grid.ox + x0 * grid.res, grid.oy + y0 * grid.res
    while True:
        payload = zlib.compress(crop.tobytes(), 1)
        if HDR.size + len(payload) <= MAX_DATAGRAM or crop.size <= 1:
            h, w = crop.shape
            return HDR.pack(MAGIC, seq, res, ox, oy, w, h, *pose2d) + payload
        crop, res = _downsample2(crop), res * 2


def decode_datagram(b):
    magic, seq, res, ox, oy, w, h, px, py, yaw = HDR.unpack_from(b)
    assert magic == MAGIC
    cells = None
    if w and h:
        cells = np.frombuffer(zlib.decompress(b[HDR.size:]), np.uint8).reshape(h, w)
    return dict(seq=seq, res=res, ox=ox, oy=oy, w=w, h=h, pose=(px, py, yaw), cells=cells)


OOD = struct.Struct("<4sQB3x3f4f3fff")  # 64 bytes
OOD_MAGIC = b"OOD1"


def encode_odom(stamp_us, reset_counter, pos, quat_wxyz, vel, pos_var, quality):
    """OOD1 datagram: FAST-LIO pose in FLU world (camera_init), body = IMU; velocity as in the
    Odometry twist (FAST-LIO publishes it in the world frame); pos_var NaN when unknown."""
    return OOD.pack(OOD_MAGIC, int(stamp_us) & 0xFFFFFFFFFFFFFFFF, int(reset_counter) & 0xFF,
                    *pos, *quat_wxyz, *vel, pos_var, quality)


def decode_odom(b):
    f = OOD.unpack(b)
    assert f[0] == OOD_MAGIC
    return dict(stamp_us=f[1], reset=f[2], pos=f[3:6], quat=f[6:10], vel=f[10:13],
                pos_var=f[13], quality=f[14])


def pos_var_from_cov(cov):
    """Mean of the x/y/z pose-covariance diagonal; NaN when absent or all zero (FAST-LIO leaves it unset)."""
    if len(cov) < 15:
        return float("nan")
    v = (cov[0] + cov[7] + cov[14]) / 3.0
    return float(v) if v > 0 and np.isfinite(v) else float("nan")


def extrapolate_pose(prev, last, ahead_s, max_ahead_s=0.25):
    """EKF2 (PX4 1.14) drops external vision when samples are > 200 ms apart, but FAST-LIO odometry
    is ~10 Hz with jitter. Between SLAM updates, predict the position linearly from the last two
    samples. prev/last: (stamp_s, (x, y, z)). Returns (x, y, z), or None when the last sample is
    older than max_ahead_s (SLAM stalled: send nothing so PX4 times the source out)."""
    if last is None or ahead_s > max_ahead_s or ahead_s < 0:
        return None
    t1, p1 = last
    if prev is None or not (0.02 < t1 - prev[0] < 0.5):
        return tuple(p1)
    t0, p0 = prev
    k = ahead_s / (t1 - t0)
    return tuple(b + (b - a) * k for a, b in zip(p0, p1))
