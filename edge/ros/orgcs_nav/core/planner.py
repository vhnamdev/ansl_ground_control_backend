"""Bounded Hybrid-A* with signed Ackermann arcs and swept body clearance."""
from dataclasses import dataclass
from functools import lru_cache
import heapq
import itertools
import math
import time

import numpy as np

from .grid import Pose, HALF_LENGTH, HALF_WIDTH, RADIUS, advance, wrap

CLEARANCES = (0.35, 0.25, 0.10, 0.0)
# Reserve most of the bounded call for tight-space lattice search.
PLAN_BUDGET_S, PLAN_BUDGET_TIGHT_S = 0.025, 0.18
REVERSE_PENALTY, CUSP_PENALTY = 1.6, 0.6
CURVATURES = tuple(i / (4 * RADIUS) for i in range(-4, 5))
LENGTHS = (0.2, 0.4, 0.6, 1.0, 1.4)


@dataclass(frozen=True)
class Segment:
    curvature: float
    length: float
    direction: int = 1

    def __post_init__(self):
        if (self.direction not in (-1, 1) or not math.isfinite(self.length) or self.length <= 0 or
                not math.isfinite(self.curvature) or abs(self.curvature) > 1/RADIUS+1e-9):
            raise ValueError("invalid path segment")

    @property
    def speed(self):
        return 0.25 if self.direction > 0 else -0.15


@dataclass
class Path:
    poses: list
    distances: list
    segments: list
    clearance: float
    parked: bool
    parked_offset: float = 0.0
    leave: float = 0.05  # clearance required in the first 0.4 m out of a parked pose (may be negative)
    unknown_tail: bool = True

    def __post_init__(self):
        # Each sample belongs to its incoming edge; at a cusp check both bodies.
        self.reverse = np.zeros(len(self.poses), dtype=bool)
        if not self.segments:
            return
        along = np.asarray(self.distances)
        boundaries = np.cumsum([s.length for s in self.segments])
        owners = np.searchsorted(boundaries, np.maximum(0, along-1e-9))
        directions = np.asarray([s.direction for s in self.segments])
        self.reverse = directions[np.minimum(owners, len(self.segments)-1)] < 0
        for i, seg in enumerate(self.segments[:-1]):
            if seg.direction != self.segments[i+1].direction:
                at = int(np.argmin(abs(along-boundaries[i])))
                self.reverse[at] = True

    @property
    def length(self):
        return self.distances[-1]


def sweep(grid, start, segments, clearance, parked=True, unknown_tail=True, offset=0.0):
    """Densely sample signed arcs. Only forward may use unknown tail/parked cells.

    Cell-square overlap and the intersample motion guard follow arc-planner.ts.
    No self-clear is applied to this collision grid.
    """
    total = sum(s.length for s in segments)
    step = min(0.02, grid.res/2)
    guard = step/2 * (1 + math.hypot(HALF_LENGTH+0.35, HALF_WIDTH+0.35)/RADIUS)
    first_forward = not segments or segments[0].direction > 0
    if grid.check(start, 0, unknown=first_forward and (parked or (unknown_tail and total <= 0.3))) < 0:
        return None
    xs, ys, yaws, distances, forwards = [], [], [], [], []
    leave = min(clearance, 0.05)
    travelled, p = 0.0, start
    for seg in segments:
        n = max(1, math.ceil(seg.length/step))
        d = np.arange(1, n+1)*seg.length/n
        signed = d*seg.direction
        yaw = p.yaw+seg.curvature*signed
        if abs(seg.curvature) < 1e-12:
            x, y = p.x+signed*math.cos(p.yaw), p.y+signed*math.sin(p.yaw)
        else:
            x = p.x+(np.sin(yaw)-math.sin(p.yaw))/seg.curvature
            y = p.y+(math.cos(p.yaw)-np.cos(yaw))/seg.curvature
        xs.append(x)
        ys.append(y)
        yaws.append(yaw)
        distances.append(travelled+d)
        forwards.append(np.full(n, seg.direction > 0))
        if seg.direction < 0 and grid.check(p, 0, unknown=False, guard=guard) < 0:
            return None
        p = advance(p, seg.curvature, seg.length*seg.direction)
        travelled += seg.length
    if distances:
        x, y, yaw, along = map(np.concatenate, (xs, ys, yaws, distances))
        # Leaving a parked pose: never closer to anything than the robot already is (cap 0.05 m), so a
        # robot parked against a chair leg can still drive away from it. Same cover/guard as below.
        start_margin = float(grid.check_many(start.x, start.y, start.yaw, 0.0,
                                             first_forward and (parked or (unknown_tail and total <= 0.3)), 0.0))
        leave = min(clearance, 0.05, start_margin - guard - 0.002)
        required = np.where(parked & (offset+along <= 0.4+1e-9), leave, clearance)
        # Unknown is allowed in the last 0.3 m and, leaving a parked pose, in the LiDAR blind spot around the body.
        leaving = parked & (offset+along <= 0.4+1e-9)
        forward = np.concatenate(forwards)
        margins = grid.check_many(x, y, yaw, required,
                                  forward & ((unknown_tail & (total-along+step/2 <= 0.3+1e-9)) | leaving), guard)
        # Negative parked clearance must never shrink the known-free body.
        if np.any(~forward) and np.any(grid.check_many(x[~forward], y[~forward], yaw[~forward],
                                                       0.0, False, guard) < 0):
            return None
        # check_many returns -1 on contact, else body distance >= the requested (possibly negative) clearance.
        if np.any(margins < np.minimum(0.0, required)):
            return None
        poses = [start]+[Pose(float(a), float(b), wrap(float(c))) for a, b, c in zip(x, y, yaw)]
        ds = [0.0]+along.tolist()
    else:
        poses, ds = [start], [0.0]
    return Path(poses, ds, list(segments), clearance, parked, offset, leave, unknown_tail)


def _shot(p, goal, direction=1):
    if direction < 0:
        tail = _shot(Pose(p.x, p.y, wrap(p.yaw+math.pi)), goal)
        return [Segment(-s.curvature, s.length, -1) for s in tail] if tail is not None else None
    dx, dy = goal[0]-p.x, goal[1]-p.y
    d2 = dx*dx+dy*dy
    if d2 < 1e-12:
        return []
    x, y = dx*math.cos(p.yaw)+dy*math.sin(p.yaw), -dx*math.sin(p.yaw)+dy*math.cos(p.yaw)
    curvature = 2*y/d2
    if abs(curvature) > 1/RADIUS + 1e-9:
        return None
    if abs(curvature) < 1e-8:
        return [Segment(0.0, x)] if x > 0 else None
    angle = 2*math.atan2(y, x)
    length = angle/curvature
    return [Segment(curvature, length)] if 0 < length <= 5.0 else None


def _connections(p, goal):
    """Free final heading: tangent connections between turning circles (CSC).

    A line between circle tangencies has C2-C1 = L*heading +
    (turn2-turn1)*R*left_normal. This also covers internal tangents.
    """
    candidates = []
    direct = _shot(p, goal)
    if direct is not None:
        candidates.append(direct)
    bearing = math.atan2(goal[1]-p.y, goal[0]-p.x)
    for yaw in (bearing+i*math.pi/4 for i in range(8)):
        for first in (-1, 1):
            ax, ay = p.x-first*RADIUS*math.sin(p.yaw), p.y+first*RADIUS*math.cos(p.yaw)
            for last in (-1, 1):
                bx, by = goal[0]-last*RADIUS*math.sin(yaw), goal[1]+last*RADIUS*math.cos(yaw)
                dx, dy = bx-ax, by-ay
                d2 = dx*dx+dy*dy
                lateral = (last-first)*RADIUS
                if d2 <= lateral*lateral+1e-12:
                    continue
                straight = math.sqrt(d2-lateral*lateral)
                heading = math.atan2(dy, dx)-math.atan2(lateral, straight)
                a = (first*(heading-p.yaw)) % (2*math.pi)
                b = (last*(yaw-heading)) % (2*math.pi)
                candidates.append([Segment(k, length) for k, length in
                                   ((first/RADIUS, a*RADIUS), (0, straight), (last/RADIUS, b*RADIUS))
                                   if length > 1e-8])
    return sorted(candidates, key=lambda chain: sum(seg.length for seg in chain))


@lru_cache(maxsize=8)
def _primitives(res, allow_reverse=False):
    step = min(0.02, res/2)
    segments, samples, owners, ends = [], [], [], []
    for direction in ((1, -1) if allow_reverse else (1,)):
        for distance in LENGTHS:
            for curvature in CURVATURES:
                idx = len(segments)
                segments.append(Segment(curvature, distance, direction))
                n = math.ceil(distance/step)
                for k in range(1, n+1):
                    d = distance*k/n
                    q = advance(Pose(0, 0, 0), curvature, d*direction)
                    samples.append((q.x, q.y, q.yaw, d))
                    owners.append(idx)
                ends.append(len(samples)-1)
    return segments, np.asarray(samples).T, np.asarray(owners), np.asarray(ends)


def plan(grid, start, goal, tolerance=0.2, parked=True, max_expansions=3500, parked_offset=0.0,
         allow_reverse=False, unknown_tail=True):
    if (not all(math.isfinite(v) for v in (*start.xy(), start.yaw, *goal, tolerance)) or tolerance <= 0):
        raise ValueError("invalid planner pose/goal")
    if math.dist(start.xy(), goal) <= tolerance:
        return Path([start], [0.0], [], 0.0, parked, parked_offset)
    if grid.check(start, 0, unknown=True) < 0:
        return None
    serial = itertools.count()
    primitives, samples, owners, ends = _primitives(grid.res, allow_reverse)
    sx, sy, syaw, sd = samples
    guard = min(0.02, grid.res/2)/2 * (1 + math.hypot(HALF_LENGTH+0.35, HALF_WIDTH+0.35)/RADIUS)
    sample_forward = np.asarray([s.direction > 0 for s in primitives])[owners]
    spatial = max(grid.res, 0.12)
    def key(p, direction=1):
        return (round((p.x-grid.ox)/spatial), round((p.y-grid.oy)/spatial),
                round((wrap(p.yaw)+math.pi)/(math.pi/36)) % 72, direction)

    def heuristic(p):
        d = math.dist(p.xy(), goal)
        angle = abs(wrap(math.atan2(goal[1]-p.y, goal[0]-p.x)-p.yaw))
        if allow_reverse:
            angle = min(angle, math.pi-angle)
        return d + 0.45 * angle

    for clearance in CLEARANCES:
        deadline = time.perf_counter()+(PLAN_BUDGET_TIGHT_S if clearance == 0 else PLAN_BUDGET_S)
        # Nodes retain their continuous pose and parent, so quantisation never
        # joins two disconnected arcs and never changes the minimum radius.
        nodes = [(start, -1, None, 0.0, 0.0)]
        costs = {key(start): 0.0}
        heap = [(heuristic(start), next(serial), 0)]
        count = 0
        while heap and count < max_expansions and time.perf_counter() < deadline:
            _, _, idx = heapq.heappop(heap)
            p, parent, incoming, length, base = nodes[idx]
            direction = incoming.direction if incoming else 1
            if base > costs.get(key(p, direction), math.inf)+1e-8:
                continue
            count += 1
            direct = _shot(p, goal)
            forward = (goal[0]-p.x)*math.cos(p.yaw)+(goal[1]-p.y)*math.sin(p.yaw) > 0
            if count == 1 and (not forward or math.dist(p.xy(), goal) > 2):
                tails = _connections(p, goal)
            else:
                tails = [direct] if direct is not None else []
            if allow_reverse:
                reverse = _shot(p, goal, -1)
                if reverse is not None:
                    tails.append(reverse)
            tails.sort(key=lambda chain: sum(s.length*(REVERSE_PENALTY if s.direction < 0 else 1) for s in chain)
                       + (CUSP_PENALTY if chain and chain[0].direction != direction else 0))
            # A positional tolerance is a goal region, not a demand to drive
            # the body all the way to an unsafe frontier cell centre.
            shortened = []
            for tail in tails:
                trim, prefix = tolerance*0.9, list(tail)
                while prefix and trim >= prefix[-1].length:
                    trim -= prefix.pop().length
                if prefix:
                    prefix[-1] = Segment(prefix[-1].curvature, prefix[-1].length-trim, prefix[-1].direction)
                    shortened.append(prefix)
            tails = [item for pair in itertools.zip_longest(tails, shortened) for item in pair if item is not None]
            for tail in tails:
                if time.perf_counter() >= deadline:
                    break
                chain = list(tail)
                q = idx
                while nodes[q][1] >= 0:
                    chain.insert(0, nodes[q][2])
                    q = nodes[q][1]
                result = sweep(grid, start, chain, clearance, parked, unknown_tail, offset=parked_offset)
                if result is not None:
                    return result
            if math.dist(p.xy(), goal) <= tolerance:
                chain, q = [], idx
                while nodes[q][1] >= 0:
                    chain.insert(0, nodes[q][2])
                    q = nodes[q][1]
                result = sweep(grid, start, chain, clearance, parked, unknown_tail, offset=parked_offset)
                if result:
                    return result
            c, sn = math.cos(p.yaw), math.sin(p.yaw)
            xs, ys, yaws = p.x+sx*c-sy*sn, p.y+sx*sn+sy*c, p.yaw+syaw
            leaving = parked & (parked_offset+length+sd <= 0.4+1e-9)
            leave = min(clearance, 0.05, grid.check(start, 0, unknown=True)-guard-0.002)
            clearances = np.where(leaving, leave, clearance)
            unknown = sample_forward & leaving
            # Reverse's body (including its starting pose) must be known free.
            reverse_start = grid.check(p, 0, unknown=False, guard=guard) >= 0 if allow_reverse else False
            # Reject blocked endpoints before checking all swept samples.
            endpoint = grid.check_many(xs[ends], ys[ends], yaws[ends], clearances[ends], unknown[ends], guard)
            eligible = endpoint >= np.minimum(0, clearances[ends])
            if not reverse_start:
                eligible &= sample_forward[ends]
            mask = eligible[owners]
            margins = grid.check_many(xs[mask], ys[mask], yaws[mask], clearances[mask], unknown[mask], guard)
            blocked = ~eligible
            np.logical_or.at(blocked, owners[mask], margins < np.minimum(0, clearances[mask]))
            for edge_idx in np.flatnonzero(~blocked):
                segment = primitives[edge_idx]
                distance, curvature = segment.length, segment.curvature
                end = advance(p, curvature, distance*segment.direction)
                margin = endpoint[edge_idx]+clearance
                travel_cost = REVERSE_PENALTY if segment.direction < 0 else 1
                cusp_cost = CUSP_PENALTY if segment.direction != direction else 0
                cost = base + cusp_cost + distance*(travel_cost + 0.15*abs(curvature)*RADIUS +
                                                    0.8*(1-max(0, margin)))
                k = key(end, segment.direction)
                if cost+1e-8 >= costs.get(k, math.inf):
                    continue
                costs[k] = cost
                nodes.append((end, idx, segment, length+distance, cost))
                heapq.heappush(heap, (cost+1.5*heuristic(end), next(serial), len(nodes)-1))
    return None


def reverse_out(grid, pose, max_distance=0.3, parked=True, parked_offset=0.0):
    """Short escape in known space, preferring straight when equally long (cap 0.8 m)."""
    if not 0 < max_distance <= 0.8:
        raise ValueError("invalid recovery distance")
    for distance in np.arange(max_distance, 0.19, -0.1):
        for curvature in (0, -1/RADIUS, 1/RADIUS, -0.5/RADIUS, 0.5/RADIUS):
            path = sweep(grid, pose, [Segment(curvature, float(distance), -1)], 0.0, parked=parked,
                         unknown_tail=False, offset=parked_offset)
            if path:
                return path
    return None


def reverse_safe(grid, pose, distance=0.3):
    """Compatibility check for a bounded straight reverse through known free cells."""
    return 0 < distance <= 0.4 and sweep(grid, pose, [Segment(0, distance, -1)], 0.0,
                                        unknown_tail=False) is not None
