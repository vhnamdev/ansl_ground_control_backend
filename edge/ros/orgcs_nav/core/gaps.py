"""Frontier gaps for the GCS AI review: where the map is still open once explore has nothing left to do."""
from dataclasses import dataclass
import math

import numpy as np


@dataclass
class Gap:
    id: str
    x: float
    y: float
    width_m: float
    dist_m: float
    reason: str


def _shift_or(mask):
    p = np.pad(mask, 1, constant_values=False)
    out = np.zeros_like(mask)
    h, w = mask.shape
    for dj in (-1, 0, 1):
        for di in (-1, 0, 1):
            out |= p[1 + dj:1 + dj + h, 1 + di:1 + di + w]
    return out


def _open_unknown(grid):
    """Unknown cells that are real unexplored space: not a small (< 0.5 m2) pocket enclosed by known cells (LiDAR shadow, hole)."""
    unknown = grid.cells == 0
    seen = np.zeros_like(unknown)
    seen[0, :] = seen[-1, :] = seen[:, 0] = seen[:, -1] = True
    seen &= unknown
    while True:  # unknown connected to the window edge, vectorised flood
        grown = _shift_or(seen) & unknown
        if (grown == seen).all():
            break
        seen = grown
    good = seen.copy()
    todo = {(int(i), int(j)) for j, i in zip(*np.nonzero(unknown & ~seen))}
    while todo:
        stack, members = [todo.pop()], []
        while stack:
            a, b = stack.pop()
            members.append((a, b))
            for dj in (-1, 0, 1):
                for di in (-1, 0, 1):
                    q = (a + di, b + dj)
                    if q in todo:
                        todo.discard(q)
                        stack.append(q)
        if len(members) * grid.res ** 2 >= 0.5:
            for a, b in members:
                good[b, a] = True
    return good


def _frontier(grid):
    # Free cell 8-adjacent to open unknown; outside the window is not unknown.
    good = _open_unknown(grid)
    good[0, :] = good[-1, :] = good[:, 0] = good[:, -1] = False  # the window's own 1-cell border is not a frontier
    return (grid.cells == 1) & _shift_or(good)


def find_gaps(grid, pose, reasons=None, min_width_m=0.3, limit=8):
    todo = {(int(i), int(j)) for j, i in zip(*np.nonzero(_frontier(grid)))}
    found = []
    while todo:
        stack, members = [todo.pop()], []
        while stack:
            a, b = stack.pop()
            members.append((a, b))
            for dj in (-1, 0, 1):
                for di in (-1, 0, 1):
                    q = (a + di, b + dj)
                    if q in todo:
                        todo.discard(q)
                        stack.append(q)
        xs, ys = [m[0] for m in members], [m[1] for m in members]
        width = max(max(xs) - min(xs) + 1, max(ys) - min(ys) + 1) * grid.res
        if width < min_width_m - 1e-9:
            continue
        mx, my = sum(xs) / len(xs), sum(ys) / len(ys)
        c = min(members, key=lambda m: (m[0] - mx) ** 2 + (m[1] - my) ** 2)
        x, y = grid.center(*c)
        found.append((math.dist((x, y), pose.xy()), x, y, width))
    found.sort()
    return [Gap(f"g{n}", x, y, round(w, 3), round(d, 3), reasons((x, y)) if reasons else "unexplored")
            for n, (d, x, y, w) in enumerate(found[:limit], 1)]


def map_summary(grid):
    free = grid.cells == 1
    known = np.nonzero(grid.cells != 0)
    if not known[0].size:
        return {"free_m2": 0.0, "frontier_m": 0.0, "min_x": grid.ox, "min_y": grid.oy, "max_x": grid.ox, "max_y": grid.oy}
    return {"free_m2": round(float(free.sum()) * grid.res ** 2, 2),
            "frontier_m": round(float(_frontier(grid).sum()) * grid.res, 2),
            "min_x": round(grid.ox + known[1].min() * grid.res, 2), "max_x": round(grid.ox + (known[1].max() + 1) * grid.res, 2),
            "min_y": round(grid.oy + known[0].min() * grid.res, 2), "max_y": round(grid.oy + (known[0].max() + 1) * grid.res, 2)}
