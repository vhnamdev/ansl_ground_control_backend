"""OLM2 wire format and constant-time conservative body collision tests."""
from dataclasses import dataclass
import math
import struct
import zlib

import numpy as np

HEADER = struct.Struct("<4sIfffIIfff")
HALF_LENGTH, HALF_WIDTH, RADIUS = 0.35, 0.225, 0.9


@dataclass(frozen=True)
class Pose:
    x: float
    y: float
    yaw: float

    def xy(self):
        return (self.x, self.y)


def wrap(a):
    return math.atan2(math.sin(a), math.cos(a))


def advance(p, curvature, distance):
    yaw = p.yaw + curvature * distance
    if abs(curvature) < 1e-12:
        return Pose(p.x + distance * math.cos(p.yaw), p.y + distance * math.sin(p.yaw), yaw)
    return Pose(p.x + (math.sin(yaw) - math.sin(p.yaw)) / curvature,
                p.y + (math.cos(p.yaw) - math.cos(yaw)) / curvature, wrap(yaw))


class Grid:
    def __init__(self, cells, resolution, origin_x, origin_y):
        a = np.asarray(cells)
        if (a.ndim != 2 or not a.size or a.size > 4_000_000 or
                not all(math.isfinite(v) for v in (resolution, origin_x, origin_y)) or
                resolution <= 0 or not np.isin(a, (0, 1, 2)).all()):
            raise ValueError("invalid occupancy grid")
        self.cells = a.astype(np.uint8, copy=True)
        self.res, self.ox, self.oy = resolution, origin_x, origin_y
        self.h, self.w = a.shape
        self.prepare()

    def padded(self, cells):
        """Unknown border: the mapper sends only its known window, and outside it is unknown, not a wall."""
        return Grid(np.pad(self.cells, cells, constant_values=0), self.res,
                    self.ox - cells * self.res, self.oy - cells * self.res)

    def cleared_footprint(self, pose, margin=0.05):
        """Copy with occupied cells inside the robot's own footprint (+margin) marked free: the robot
        physically stands there, so such cells are mapping error next to a wall, not obstacles."""
        yy, xx = np.indices(self.cells.shape)
        dx = self.ox + (xx + 0.5)*self.res - pose.x
        dy = self.oy + (yy + 0.5)*self.res - pose.y
        c, s = math.cos(pose.yaw), math.sin(pose.yaw)
        inside = ((np.abs(dx*c + dy*s) <= HALF_LENGTH + margin) &
                  (np.abs(-dx*s + dy*c) <= HALF_WIDTH + margin) & (self.cells == 2))
        if not inside.any():
            return self
        cells = self.cells.copy()
        cells[inside] = 1
        return Grid(cells, self.res, self.ox, self.oy)

    def cell(self, x, y):
        return math.floor((x - self.ox) / self.res), math.floor((y - self.oy) / self.res)

    def center(self, i, j):
        return (self.ox + (int(i) + 0.5) * self.res,
                self.oy + (int(j) + 0.5) * self.res)

    def value(self, x, y):
        i, j = self.cell(x, y)
        return int(self.cells[j, i]) if 0 <= i < self.w and 0 <= j < self.h else 0

    def prepare(self):
        """Build truncated exact squared Euclidean fields to full cell squares.

        Horizontal nearest sites are found by cumulative scans. The vertical
        minimum is separable; distances beyond 2 m are clipped (a lower bound).
        This uses only numpy, with bounded temporary storage, even on large maps.
        Grid construction publishes immutable cells and cached fields together.
        """
        fields = []
        cap = 2.0
        self.field_res = self.res/2
        h, w = self.h*2+1, self.w*2+1
        x = np.arange(w)[None, :]
        for original in (self.cells == 2, self.cells != 1):
            original = np.repeat(np.repeat(original, 2, axis=0), 2, axis=1)
            # At lattice vertices, the nearest point of a cell square is also
            # a lattice vertex. Mark all four corners of each blocked square.
            blocked = np.zeros((h, w), bool)
            for dj, di in ((0, 0), (0, 1), (1, 0), (1, 1)):
                blocked[dj:dj+self.h*2, di:di+self.w*2] |= original
            left = np.maximum.accumulate(np.where(blocked, x, -1000000000), axis=1)
            right = np.minimum.accumulate(np.where(blocked, x, 1000000000)[:, ::-1], axis=1)[:, ::-1]
            horizontal = np.minimum((np.minimum(x-left, right-x)*self.field_res)**2, cap*cap)
            squared = horizontal.copy()
            for shift in range(1, min(h, math.ceil(cap/self.field_res)+1)):
                dy2 = (shift*self.field_res)**2
                np.minimum(squared[shift:], horizontal[:-shift]+dy2, out=squared[shift:])
                np.minimum(squared[:-shift], horizontal[shift:]+dy2, out=squared[:-shift])
            fields.append(squared)
        self.occupied_distance, self.blocked_distance = fields
        self.cells.flags.writeable = False
        for field in fields:
            field.flags.writeable = False
        return self

    def check_many(self, x, y, yaw, clearance=0.0, unknown=False, guard=0.0,
                   cover=(4, 3), alternative=True):
        """O(1) per pose: a conservative twelve-circle cover of the rectangle.

        Divide the inflated rectangle into 4 x 3 boxes and circumscribe each
        box. Their union contains every point of the rectangle. A second cover
        of twelve longitudinal strips preserves tight corridor clearances.
        Either complete cover suffices; never combine pieces of the two.
        Fields measure full occupied squares, accounting for cell extent more
        precisely than subtracting a cell half diagonal from centre distances.
        Off-map checks use the actual rectangle's axis-aligned bounds.
        """
        x, y, yaw, clearance, unknown = np.broadcast_arrays(x, y, yaw, clearance, unknown)
        c, s = np.cos(yaw), np.sin(yaw)
        hl, hw = HALF_LENGTH+clearance+guard, HALF_WIDTH+clearance+guard
        ex, ey = abs(c)*hl+abs(s)*hw, abs(s)*hl+abs(c)*hw
        boundary = np.minimum.reduce((x-self.ox-ex, self.ox+self.w*self.res-x-ex,
                                      y-self.oy-ey, self.oy+self.h*self.res-y-ey))
        nx, ny = cover
        radius = np.hypot(hl/nx, hw/ny)
        u = np.repeat((2*np.arange(nx)+1)/nx-1, ny)
        v = np.tile((2*np.arange(ny)+1)/ny-1, nx)
        cx = x[..., None]+u*hl[..., None]*c[..., None]-v*hw[..., None]*s[..., None]
        cy = y[..., None]+u*hl[..., None]*s[..., None]+v*hw[..., None]*c[..., None]
        fx, fy = (cx-self.ox)/self.field_res, (cy-self.oy)/self.field_res
        ix = np.clip(np.floor(fx).astype(int), 0, self.w*2-1)
        iy = np.clip(np.floor(fy).astype(int), 0, self.h*2-1)
        tx, ty = fx-ix, fy-iy
        bound = np.zeros(cx.shape)
        for di, dj in ((0, 0), (0, 1), (1, 0), (1, 1)):
            weight = (tx if di else 1-tx)*(ty if dj else 1-ty)
            distance = np.where(unknown[..., None], self.occupied_distance[iy+dj, ix+di],
                                self.blocked_distance[iy+dj, ix+di])
            bound += weight*distance
        # Squared distance to any closed set minus |position|^2 is concave.
        # Bilinear interpolation minus sample variance is therefore a lower
        # bound, including where the nearest obstacle changes.
        bound = np.sqrt(np.maximum(0, bound-(tx*(1-tx)+ty*(1-ty))*self.field_res**2))
        margin = np.min(bound, axis=-1)-radius
        result = np.where((boundary <= 0) | (margin <= 0), -1.0,
                          np.minimum(1.0, np.minimum(boundary+clearance, margin+clearance)))
        if alternative:
            failed = (result < 0) & (boundary > 0)
            if np.any(failed):
                result = np.array(result, copy=True)
                result[failed] = self.check_many(x[failed], y[failed], yaw[failed], clearance[failed],
                                                 unknown[failed], guard, (12, 1), False)
        return result

    def check(self, p, clearance=0.0, unknown=False, guard=0.0):
        c, s = math.cos(p.yaw), math.sin(p.yaw)
        hl, hw = HALF_LENGTH+clearance+guard, HALF_WIDTH+clearance+guard
        ex, ey = abs(c)*hl+abs(s)*hw, abs(s)*hl+abs(c)*hw
        boundary = min(p.x-self.ox-ex, self.ox+self.w*self.res-p.x-ex,
                       p.y-self.oy-ey, self.oy+self.h*self.res-p.y-ey)
        if boundary <= 0:
            return -1.0
        radius = math.hypot(hl/4, hw/3)
        field = self.occupied_distance if unknown else self.blocked_distance
        margin = math.inf
        for u in (-0.75, -0.25, 0.25, 0.75):
            for v in (-2/3, 0, 2/3):
                fx = (p.x+u*hl*c-v*hw*s-self.ox)/self.field_res
                fy = (p.y+u*hl*s+v*hw*c-self.oy)/self.field_res
                ix, iy = min(self.w*2-1, max(0, math.floor(fx))), min(self.h*2-1, max(0, math.floor(fy)))
                tx, ty = fx-ix, fy-iy
                squared = ((1-tx)*(1-ty)*field[iy, ix] + tx*(1-ty)*field[iy, ix+1] +
                           (1-tx)*ty*field[iy+1, ix] + tx*ty*field[iy+1, ix+1] -
                           (tx*(1-tx)+ty*(1-ty))*self.field_res**2)
                bound = math.sqrt(max(0, squared))
                margin = min(margin, bound-radius)
                if margin <= 0:
                    return float(self.check_many(p.x, p.y, p.yaw, clearance, unknown, guard, (12, 1), False))
        return min(1.0, boundary+clearance, margin+clearance)


@dataclass(frozen=True)
class Frame:
    seq: int
    pose: Pose
    grid: object  # None on a mapper-liveness/pose-only frame.


def decode_olm2(data):
    if not HEADER.size <= len(data) <= 65507:
        raise ValueError("invalid OLM2 size")
    magic, seq, res, ox, oy, w, h, x, y, yaw = HEADER.unpack_from(data)
    if magic != b"OLM2" or not all(map(math.isfinite, (res, ox, oy, x, y, yaw))) or res <= 0:
        raise ValueError("invalid OLM2 header")
    if w == h == 0:
        if len(data) != HEADER.size:
            raise ValueError("pose frame has payload")
        return Frame(seq, Pose(x, y, yaw), None)
    if not w or not h or w * h > 4_000_000:
        raise ValueError("invalid OLM2 dimensions")
    decoder = zlib.decompressobj()
    try:
        raw = decoder.decompress(data[HEADER.size:], w * h + 1)
    except zlib.error as e:
        raise ValueError("invalid OLM2 zlib") from e
    if len(raw) != w * h or not decoder.eof or decoder.unused_data or decoder.unconsumed_tail:
        raise ValueError("invalid OLM2 payload")
    return Frame(seq, Pose(x, y, yaw), Grid(np.frombuffer(raw, np.uint8).reshape(h, w), res, ox, oy))
