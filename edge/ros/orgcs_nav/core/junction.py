"""Pure, bounded local corridor detection and swept Ackermann entry checks.

Angles are radians relative to the supplied body heading; unknown is never
counted as corridor floor. No clocks, navigation state or map mutation here.
"""
from dataclasses import dataclass
import math

import numpy as np

from .grid import HALF_LENGTH, HALF_WIDTH, RADIUS, Pose, wrap
from .planner import Segment, sweep

MIN_WIDTH = 2 * HALF_WIDTH + 0.2
MIN_LENGTH = 1.2
# Owner (2026-12-05): door alcoves and recesses beside a corridor are not junctions. A side branch
# must look like a real corridor before the robot stops to look.
SIDE_MIN_LENGTH = 3.0
SIDE_MIN_WIDTH = 1.0
HORIZON = 3.5
LOOKAHEAD = HALF_LENGTH + 0.6  # 0.6 m ahead of the front of the body


@dataclass(frozen=True)
class Branch:
    kind: str
    angle: float
    free_length: float
    width: float
    unknown_mass: float  # m² of unique unknown cells beyond the free strip
    path: object = None

    @property
    def feasible(self):
        return self.path is not None

    @property
    def score(self):
        return (2 * self.unknown_mass + self.width -
                0.3 * self.path.length) if self.feasible else -math.inf


@dataclass(frozen=True)
class Junction:
    pose: object
    branches: tuple

    @property
    def kind(self):
        return "4-way" if len(self.branches) == 3 else ("T" if len(self.branches) == 2 else "corridor")


def _values(grid, x, y):
    i = np.floor((x-grid.ox)/grid.res).astype(int)
    j = np.floor((y-grid.oy)/grid.res).astype(int)
    inside = (i >= 0) & (i < grid.w) & (j >= 0) & (j < grid.h)
    return np.where(inside, grid.cells[np.clip(j, 0, grid.h-1), np.clip(i, 0, grid.w-1)], 0)


def free_length(grid, pose, angle, limit=3.0, unknown_ok=False):
    """Known-free distance from the pose along an absolute angle (stops at occupied or unknown).

    Cells outside the grid read as unknown, so with unknown_ok they are passable up to `limit`.
    unknown_ok: only occupied cells stop the ray (outdoor chain extension past the sensed range)."""
    d = np.arange(0.0, limit + grid.res/2, grid.res/2)
    v = _values(grid, pose.x + d*math.cos(angle), pose.y + d*math.sin(angle))
    blocked = np.flatnonzero((v == 2) if unknown_ok else (v != 1))
    return float(d[blocked[0]]) if len(blocked) else float(limit)


def _entry(grid, pose, center, angle):
    """A small library of forward entries, verified by the existing full sweep.

    shortcut: this is a feasibility witness, not a complete local search; the
    normal lattice/recovery still handles entries outside this short library.
    """
    ahead = (center.x-pose.x)*math.cos(pose.yaw)+(center.y-pose.y)*math.sin(pose.yaw)
    for lead in (max(0.0, ahead-RADIUS*math.sin(abs(angle))), 0.2, 0.4):
        chain = [Segment(0, lead)] if lead > 1e-8 else []
        if abs(angle) > 1e-8:
            chain.append(Segment(math.copysign(1/RADIUS, angle), RADIUS*abs(angle)))
        along = ((lead-ahead)*math.cos(angle) + RADIUS*math.sin(abs(angle)))
        # Prefer an entry beyond the bias-release distance; a shorter witness
        # still permits decisions when corner occlusion limits known floor.
        for horizon in (1.9, 1.2):
            path = sweep(grid, pose, chain+[Segment(0, max(0.2, horizon-along))], 0.0,
                         parked=False, unknown_tail=False)
            if path is not None:
                return path
    return None


def detect_junction(grid, pose, require_junction=True):
    """Find >=0.65 m free strips >=1.2 m long, up to 0.6 m ahead of the nose.

    Sample strips at <= half-cell spacing. Extended occupied shoulders establish
    separate corridor axes;
    unknown boundaries and isolated speckles cannot create room junctions.
    Rearward corridors are ignored. Work depends on the window, not map area.
    """
    step = min(0.05, grid.res/2)
    angles = np.deg2rad(np.arange(-180, 180, 5))
    directions = pose.yaw+angles
    c, s = np.cos(directions)[:, None, None], np.sin(directions)[:, None, None]
    distances = np.arange(0, HORIZON+step/2, step)[None, :, None]
    half = MIN_WIDTH/2
    lateral = np.linspace(-half, half, math.ceil(2*half/step)+1)[None, None, :]
    best = None
    centers = [0.0, 0.3, 0.6, LOOKAHEAD]
    # Narrow exits need an origin on their centreline, which the coarse
    # lookahead samples can straddle. Add centres of visible lateral openings.
    cross = np.arange(-2, 2+step/2, step)
    for side in (-MIN_LENGTH, MIN_LENGTH):
        line = _values(grid, pose.x+cross*math.cos(pose.yaw)-side*math.sin(pose.yaw),
                       pose.y+cross*math.sin(pose.yaw)+side*math.cos(pose.yaw)) == 1
        edges = np.diff(np.r_[False, line, False].astype(int))
        for start, stop in zip(np.flatnonzero(edges == 1), np.flatnonzero(edges == -1)):
            at = float((cross[start]+cross[stop-1])/2)
            if ((stop-start)*step >= MIN_WIDTH and -HALF_LENGTH <= at <= LOOKAHEAD and
                    all(abs(at-previous) >= 0.01 for previous in centers)):
                centers.append(at)
    for ahead in centers:
        center = Pose(pose.x+ahead*math.cos(pose.yaw), pose.y+ahead*math.sin(pose.yaw), pose.yaw)
        floor = np.all(_values(grid, center.x+distances*c-lateral*s,
                              center.y+distances*s+lateral*c) == 1, axis=2)
        lengths = np.sum(np.logical_and.accumulate(floor, axis=1), axis=1)*step-step
        open_angles = lengths >= MIN_LENGTH-1e-9
        indices = np.flatnonzero(open_angles)
        if not len(indices):
            continue
        cross_step = min(0.1, grid.res)
        across = np.arange(-2.0, 2.0+cross_step/2, cross_step)
        sections = np.arange(0.8, 2.4+cross_step/2, cross_step)
        cc, ss = c[indices], s[indices]
        values = _values(grid, center.x+sections[None, :, None]*cc-across*ss,
                         center.y+sections[None, :, None]*ss+across*cc)
        free = values == 1
        mid = int(np.argmin(abs(across)))
        left = np.sum(np.logical_and.accumulate(free[:, :, mid::-1], axis=2), axis=2)
        right = np.sum(np.logical_and.accumulate(free[:, :, mid:], axis=2), axis=2)
        wall_left = np.take_along_axis(values, np.maximum(0, mid-left)[:, :, None], axis=2)[:, :, 0] == 2
        wall_right = np.take_along_axis(values, np.minimum(len(across)-1, mid+right)[:, :, None], axis=2)[:, :, 0] == 2
        valid = sections[None, :] <= lengths[indices, None]+1e-9
        wall_left &= valid
        wall_right &= valid
        widths = np.min(np.where(valid, (left+right-1)*cross_step, np.inf), axis=1)

        def slopes(wall, boundary):
            count = np.sum(wall, axis=1)
            mean_d = np.sum(sections*wall, axis=1)/np.maximum(1, count)
            mean_b = np.sum(boundary*wall, axis=1)/np.maximum(1, count)
            slope = np.sum((sections-mean_d[:, None])*(boundary-mean_b[:, None])*wall, axis=1)
            slope /= np.maximum(1e-9, np.sum((sections-mean_d[:, None])**2*wall, axis=1))
            return count*cross_step, slope

        support_l, slope_l = slopes(wall_left, -left*cross_step)
        support_r, slope_r = slopes(wall_right, right*cross_step)
        degrees = np.rad2deg(angles[indices])
        # A real incoming corridor has extended parallel walls on both sides.
        # Side exits may have one shoulder occluded by the junction's corner.
        incoming = ((abs(degrees) >= 150) & (support_l >= 0.6-1e-9) & (support_r >= 0.6-1e-9) &
                    (abs(slope_l) <= 0.2) & (abs(slope_r) <= 0.2) & (widths >= MIN_WIDTH))
        if not np.any(incoming):
            continue
        drift = np.where(support_l >= support_r, slope_l, slope_r)
        eligible = (np.maximum(support_l, support_r) >= 0.4-1e-9) & (abs(drift) <= 0.2) & (widths >= MIN_WIDTH)
        branches = []
        for kind, nominal in (("straight", 0), ("left", 90), ("right", -90)):
            options = np.flatnonzero(eligible & (abs(degrees-nominal) <= 30+1e-9))
            if not len(options):
                continue
            k = min(options, key=lambda k: (round(abs(float(drift[k])), 2), -round(float(lengths[indices[k]]), 1),
                                           abs(degrees[k]-nominal)))
            i = indices[k]
            angle, length, width = float(angles[i]), float(lengths[i]), float(widths[k])
            cs, sn = math.cos(pose.yaw+angle), math.sin(pose.yaw+angle)
            # Count unique unknown cell centres in a bounded rectangle at the end.
            end = min(HORIZON, length)
            reach = end+1.0
            n = math.ceil(reach/grid.res)+1
            ci, cj = grid.cell(center.x, center.y)
            jj, ii = np.mgrid[max(0, cj-n):min(grid.h, cj+n+1), max(0, ci-n):min(grid.w, ci+n+1)]
            dx, dy = grid.ox+(ii+0.5)*grid.res-center.x, grid.oy+(jj+0.5)*grid.res-center.y
            forward, side = dx*cs+dy*sn, -dx*sn+dy*cs
            # Clip gain at the first mapped end wall, including walls beyond
            # the conservative strip end. Corner occlusion can shorten strips.
            probe = np.arange(end, reach+step/2, step)
            wall = np.flatnonzero(_values(grid, center.x+probe*cs, center.y+probe*sn) == 2)
            if len(wall):
                reach = float(probe[wall[0]])
            unseen = (grid.cells[jj, ii] == 0) & (forward >= end) & (forward <= reach) & (abs(side) <= width/2)
            ux, uy = dx[unseen]+center.x, dy[unseen]+center.y
            # Exclude unknown behind mapped side walls when an oblique strip
            # projects its end rectangle beyond a corridor shoulder.
            sx, sy = center.x+min(end, 1.2)*cs, center.y+min(end, 1.2)*sn
            fractions = np.linspace(0, 1, math.ceil((reach+width)/step)+1)[:, None]
            visible = np.all(_values(grid, sx+(ux-sx)*fractions, sy+(uy-sy)*fractions) != 2, axis=0)
            mass = float(np.count_nonzero(visible)*grid.res**2)
            if kind != "straight" and (length < SIDE_MIN_LENGTH or width < SIDE_MIN_WIDTH):
                continue
            branches.append(Branch(kind, angle, length, width, mass))
        branches = tuple(branches)
        if require_junction and not any(b.kind != "straight" for b in branches):
            continue
        if len(branches) >= (2 if require_junction else 1) and (best is None or len(branches) > len(best.branches)):
            best = Junction(center, branches)
            if len(branches) == 3:
                break
    if best is None:
        return None
    return Junction(best.pose, tuple(Branch(b.kind, b.angle, b.free_length, b.width, b.unknown_mass,
                                           _entry(grid, pose, best.pose, b.angle)) for b in best.branches))


def decide(junction):
    """Prefer an unexplored safe straight; otherwise rank safe unexplored sides."""
    if junction is None:
        return None, "openings disappeared after mapping"
    # Owner rule: straight has priority whenever it can be driven (explored or not).
    straight = next((b for b in junction.branches if b.kind == "straight" and b.feasible), None)
    if straight:
        return straight, "straight is feasible (straight has priority)"
    choices = [b for b in junction.branches if b.feasible and b.unknown_mass > 0]
    sides = [b for b in choices if b.kind != "straight"]
    if sides:
        return max(sides, key=lambda b: b.score), "best feasible unexplored side (mass, width, path length)"
    return None, "no feasible unexplored branch; normal frontier/recovery"


def in_branch(xy, origin, yaw):
    dx, dy = xy[0]-origin[0], xy[1]-origin[1]
    return abs(wrap(math.atan2(dy, dx)-yaw)) <= math.pi/6
