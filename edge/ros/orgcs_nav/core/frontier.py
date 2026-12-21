"""Single-robot port of frontier.ts clustering, scoring and sector rules.

The holonomic route ranks targets only; the lattice planner verifies the body.
"""
from dataclasses import dataclass
import heapq
import math

import numpy as np

from .grid import wrap
from .junction import in_branch


@dataclass
class Target:
    xy: tuple
    route: list
    kind: str
    cost: float


def in_sector(x, y, sector):
    return sector is None or ((x - sector.x) * math.cos(sector.yaw) +
                              (y - sector.y) * math.sin(sector.yaw) >= 0.3 - 1e-9)


def reachable(grid, pose):
    cells = grid.cells.copy()
    yy, xx = np.indices(cells.shape)
    wx, wy = grid.ox + (xx + 0.5) * grid.res, grid.oy + (yy + 0.5) * grid.res
    cells[np.hypot(wx - pose.x, wy - pose.y) <= 0.45] = 1
    blocked = np.zeros_like(cells, dtype=bool)
    for j, i in zip(*np.nonzero(cells == 2)):
        isolated = np.count_nonzero(cells[max(0, j-1):j+2, max(0, i-1):i+2] == 2) == 1
        radius = 0.2 if isolated else 0.25
        n = math.ceil(radius / grid.res)
        for dj in range(-n, n+1):
            for di in range(-n, n+1):
                if (math.hypot(di, dj) * grid.res <= radius + 1e-8 and
                        0 <= i+di < grid.w and 0 <= j+dj < grid.h):
                    blocked[j+dj, i+di] = True
    free = (cells == 1) & ~blocked
    dist = np.full(cells.shape, np.inf)
    prev = {}
    start = grid.cell(pose.x, pose.y)
    i, j = start
    heap = []
    if 0 <= i < grid.w and 0 <= j < grid.h and free[j, i]:
        dist[j, i] = math.dist(pose.xy(), grid.center(i, j))
        heap = [(dist[j, i], i, j)]
    while heap:
        d, i, j = heapq.heappop(heap)
        if d > dist[j, i]:
            continue
        for dj in (-1, 0, 1):
            for di in (-1, 0, 1):
                a, b = i+di, j+dj
                if (not (di or dj) or not 0 <= a < grid.w or not 0 <= b < grid.h or
                        not free[b, a] or (di and dj and (not free[j, a] or not free[b, i]))):
                    continue
                nd = d + math.hypot(di, dj) * grid.res
                if nd < dist[b, a]:
                    dist[b, a] = nd
                    prev[a, b] = (i, j)
                    heapq.heappush(heap, (nd, a, b))
    return cells, free, dist, prev


def select_frontiers(grid, pose, sector=None, visited=(), branch=None):
    cells, free, dist, prev = reachable(grid, pose)
    def allowed(xy):
        return in_sector(*xy, sector) and (branch is None or in_branch(xy, *branch))
    frontier = np.zeros_like(free)
    frontier[1:-1, 1:-1] = free[1:-1, 1:-1] & (
        (cells[1:-1, :-2] == 0) | (cells[1:-1, 2:] == 0) |
        (cells[:-2, 1:-1] == 0) | (cells[2:, 1:-1] == 0))
    def near(xy):
        return min((math.dist(xy, p) for p in visited), default=math.inf)

    def route(cell):
        path = [cell]
        while path[-1] in prev:
            path.append(prev[path[-1]])
        return [grid.center(*p) for p in reversed(path)]

    def score(cell):
        path = route(cell)
        ahead = next((p for p in path if math.dist(p, pose.xy()) >= 0.8), path[-1])
        return dist[cell[1], cell[0]] + 1.5 * abs(wrap(math.atan2(ahead[1]-pose.y, ahead[0]-pose.x)-pose.yaw))

    def target(cell, kind):
        # Same 1.5 m prefix as the web planner. The body planner may shorten it.
        path, length, at, kept = route(cell), 0.0, pose.xy(), []
        for xy in path:
            d = math.dist(xy, at)
            if length + d > 1.5 + 1e-9:
                break
            kept.append(xy)
            length += d
            at = xy
        if (kept and allowed(kept[-1]) and near(kept[-1]) >= (0.6 if kind == "frontier" else 1.2)
                and math.dist(kept[-1], pose.xy()) >= (0.6 if kind == "frontier" else 1.2)):
            return Target(kept[-1], kept, kind, score(cell))
        return None

    candidates, seen = [], set()
    for j, i in zip(*np.nonzero(frontier)):
        if (i, j) in seen:
            continue
        stack, members = [(i, j)], []
        seen.add((i, j))
        while stack:
            a, b = stack.pop()
            members.append((a, b))
            for dj in (-1, 0, 1):
                for di in (-1, 0, 1):
                    q = (a+di, b+dj)
                    if (0 <= q[0] < grid.w and 0 <= q[1] < grid.h and frontier[q[1], q[0]] and q not in seen):
                        seen.add(q)
                        stack.append(q)
        if len(members) < max(1, math.floor(0.4/grid.res + 0.5)):
            continue
        eligible = [p for p in members if math.isfinite(dist[p[1], p[0]]) and dist[p[1], p[0]] >= 0.6
                    and allowed(grid.center(*p)) and near(grid.center(*p)) >= 0.6]
        for cell in sorted(eligible, key=score):
            t = target(cell, "frontier")
            if t:
                candidates.append(t)
                break
    if not candidates:
        eligible = [(i, j) for j, i in zip(*np.nonzero(np.isfinite(dist)))
                    if allowed(grid.center(i, j)) and near(grid.center(i, j)) >= 1.2
                    and math.dist(grid.center(i, j), pose.xy()) >= 1.2]
        eligible.sort(key=lambda p: score(p) - 0.5 * min(3, near(grid.center(*p))))
        for cell in eligible:
            t = target(cell, "cover")
            if t:
                if not any(math.dist(t.xy, c.xy) < 0.3 for c in candidates):
                    candidates.append(t)
                if len(candidates) >= 8:
                    break
    return sorted(candidates, key=lambda c: c.cost)
