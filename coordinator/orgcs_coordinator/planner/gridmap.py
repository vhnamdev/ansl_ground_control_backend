"""Map agent: an occupancy grid built from what the scout UAV reports, and A* for ground robots.
Cells: UNKNOWN (never seen), FREE (inside the UAV sensor footprint), BLOCKED (an obstacle the UAV found, inflated by
the robot clearance). A* may cross unknown cells at a higher cost, so known-free shortcuts win."""
import base64
import heapq
import math

UNKNOWN, FREE, BLOCKED = 0, 1, 2
M_PER_DEG = 111320.0
UNKNOWN_COST = 1.5            # a metre of unknown ground costs 1.5 m of known-free ground
CLEARANCE_M = 2.0
MAX_CELLS = 400               # per side


class GridMap:
    def __init__(self, lat0, lon0, half_m, cell_m=4.0):
        self.cell = max(cell_m, 2 * half_m / MAX_CELLS)
        self.n = int(math.ceil(2 * half_m / self.cell))
        self.half = self.n * self.cell / 2
        self.lat0, self.lon0, self.k = lat0, lon0, math.cos(math.radians(lat0))
        self.cells = bytearray(self.n * self.n)
        self.obstacles, self.version = {}, 0

    @classmethod
    def around(cls, points, margin_m=150.0):
        """A square grid covering every (lat, lon) in points plus a margin."""
        lat0 = sum(p[0] for p in points) / len(points)
        lon0 = sum(p[1] for p in points) / len(points)
        g = cls(lat0, lon0, 1.0)
        far = max(max(abs(x), abs(y)) for x, y in (g.xy(*p) for p in points))
        return cls(lat0, lon0, min(far + margin_m, 1500.0))

    # ------------------------------------------------------------ geometry
    def xy(self, lat, lon):
        return (lon - self.lon0) * self.k * M_PER_DEG, (lat - self.lat0) * M_PER_DEG

    def latlon(self, x, y):
        return self.lat0 + y / M_PER_DEG, self.lon0 + x / (self.k * M_PER_DEG)

    def ij(self, lat, lon):
        x, y = self.xy(lat, lon)
        i, j = int((y + self.half) // self.cell), int((x + self.half) // self.cell)
        return (i, j) if 0 <= i < self.n and 0 <= j < self.n else None

    def center(self, i, j):
        return (j + .5) * self.cell - self.half, (i + .5) * self.cell - self.half

    def at(self, i, j):
        return self.cells[i * self.n + j]

    def _set(self, i, j, v):
        self.cells[i * self.n + j] = v

    def _box(self, x0, y0, x1, y1):
        i0, i1 = max(0, int((y0 + self.half) // self.cell)), min(self.n - 1, int((y1 + self.half) // self.cell))
        j0, j1 = max(0, int((x0 + self.half) // self.cell)), min(self.n - 1, int((x1 + self.half) // self.cell))
        return ((i, j) for i in range(i0, i1 + 1) for j in range(j0, j1 + 1))

    # ------------------------------------------------------------ updates
    def observe(self, lat, lon, radius_m):
        """The UAV saw a disc of ground: unknown cells there become free."""
        x, y = self.xy(lat, lon)
        changed = False
        for i, j in self._box(x - radius_m, y - radius_m, x + radius_m, y + radius_m):
            cx, cy = self.center(i, j)
            if self.at(i, j) == UNKNOWN and (cx - x) ** 2 + (cy - y) ** 2 <= radius_m ** 2:
                self._set(i, j, FREE)
                changed = True
        self.version += changed
        return changed

    def add_obstacle(self, oid, poly):
        """poly: [[lat, lon], ...]. Cells within CLEARANCE_M of it become blocked. False if already known."""
        if oid in self.obstacles or len(poly) < 3:
            return False
        self.obstacles[oid] = [[float(a), float(b)] for a, b in poly]
        q = [self.xy(a, b) for a, b in poly]
        xs, ys = [p[0] for p in q], [p[1] for p in q]
        r = CLEARANCE_M + self.cell / 2
        for i, j in self._box(min(xs) - r, min(ys) - r, max(xs) + r, max(ys) + r):
            cx, cy = self.center(i, j)
            if _inside(cx, cy, q) or _dist(cx, cy, q) <= r:
                self._set(i, j, BLOCKED)
        self.version += 1
        return True

    # ------------------------------------------------------------ queries
    def clear(self, a, b):
        """True when the straight segment a -> b (cells) touches no blocked cell."""
        return all(self.at(i, j) != BLOCKED for i, j in _line(a, b))

    def blocked_path(self, pts):
        """True when the polyline [[lat, lon], ...] crosses a blocked cell (parts outside the map are ignored)."""
        cs = [self.ij(*p) for p in pts]
        return any(a and b and not self.clear(a, b) for a, b in zip(cs, cs[1:]))

    def _nearest_open(self, c):
        if self.at(*c) != BLOCKED:
            return c
        seen, q = {c}, [c]
        while q:
            nq = []
            for i, j in q:
                for di, dj in ((1, 0), (-1, 0), (0, 1), (0, -1)):
                    v = (i + di, j + dj)
                    if 0 <= v[0] < self.n and 0 <= v[1] < self.n and v not in seen:
                        if self.at(*v) != BLOCKED:
                            return v
                        seen.add(v)
                        nq.append(v)
            q = nq
        return None

    def astar(self, start, goal):
        """start, goal: (lat, lon). -> ([[lat, lon], ...] from after the start to the goal, length_m) or None when
        either end is off the map or no route exists. The robot's own cell may be blocked (it is already there)."""
        s, g = self.ij(*start), self.ij(*goal)
        if s is None or g is None:
            return None
        g0, g = g, self._nearest_open(g)
        if g is None:
            return None
        if g != g0:                                   # the goal is inside an obstacle: stop at the nearest open cell
            goal = self.latlon(*self.center(*g))
        n, cell = self.n, self.cell
        D2 = math.sqrt(2)

        def h(c):
            di, dj = abs(c[0] - g[0]), abs(c[1] - g[1])
            return (max(di, dj) + (D2 - 1) * min(di, dj)) * cell

        best, came, openq = {s: 0.0}, {}, [(h(s), 0.0, s)]
        while openq:
            _, d, c = heapq.heappop(openq)
            if c == g:
                break
            if d > best.get(c, math.inf):
                continue
            for di in (-1, 0, 1):
                for dj in (-1, 0, 1):
                    if not (di or dj):
                        continue
                    v = (c[0] + di, c[1] + dj)
                    if not (0 <= v[0] < n and 0 <= v[1] < n):
                        continue
                    st = self.at(*v)
                    if st == BLOCKED:
                        continue
                    if di and dj and (self.at(c[0] + di, c[1]) == BLOCKED or self.at(c[0], c[1] + dj) == BLOCKED):
                        continue                                    # no corner cutting
                    nd = d + cell * (D2 if di and dj else 1) * (UNKNOWN_COST if st == UNKNOWN else 1)
                    if nd < best.get(v, math.inf):
                        best[v], came[v] = nd, c
                        heapq.heappush(openq, (nd + h(v), nd, v))
        if g not in best:
            return None
        cells = [g]
        while cells[-1] != s:
            cells.append(came[cells[-1]])
        cells.reverse()
        keep = [cells[0]]                       # string pulling: jump to the farthest cell in clear sight
        k = 0
        while k < len(cells) - 1:
            m = len(cells) - 1
            while m > k + 1 and not self.clear(cells[k], cells[m]):
                m -= 1
            keep.append(cells[m])
            k = m
        pts = [list(start)] + [list(self.latlon(*self.center(i, j))) for i, j in keep[1:-1]] + [list(goal)]
        length = sum(math.dist(self.xy(*a), self.xy(*b)) for a, b in zip(pts, pts[1:]))
        return [[round(a, 7), round(b, 7)] for a, b in pts[1:]], length

    def public(self):
        s_lat, w_lon = self.latlon(-self.half, -self.half)
        n_lat, e_lon = self.latlon(self.half, self.half)
        return dict(south=s_lat, west=w_lon, north=n_lat, east=e_lon, rows=self.n, cols=self.n, cell_m=self.cell,
                    cells=base64.b64encode(bytes(self.cells)).decode(), version=self.version,
                    obstacles=[dict(id=k, points=[dict(lat=a, lon=b) for a, b in v]) for k, v in self.obstacles.items()])


def _inside(x, y, q):
    c = False
    for (x1, y1), (x2, y2) in zip(q, q[-1:] + q[:-1]):
        if (y1 > y) != (y2 > y) and x < x1 + (y - y1) * (x2 - x1) / (y2 - y1):
            c = not c
    return c


def _dist(x, y, q):
    best = math.inf
    for (x1, y1), (x2, y2) in zip(q, q[-1:] + q[:-1]):
        dx, dy = x2 - x1, y2 - y1
        t = max(0., min(1., ((x - x1) * dx + (y - y1) * dy) / ((dx * dx + dy * dy) or 1)))
        best = min(best, math.hypot(x - x1 - t * dx, y - y1 - t * dy))
    return best


def _line(a, b):
    """Grid cells on the segment a -> b (supercover-ish Bresenham, both ends included)."""
    (i0, j0), (i1, j1) = a, b
    di, dj = abs(i1 - i0), abs(j1 - j0)
    si, sj = (1 if i1 > i0 else -1), (1 if j1 > j0 else -1)
    err, out = di - dj, [(i0, j0)]
    while (i0, j0) != (i1, j1):
        e2 = 2 * err
        if e2 > -dj:
            err -= dj
            i0 += si
        if e2 < di:
            err += di
            j0 += sj
        out.append((i0, j0))
    return out


def fit(old, points):
    """The old map when it covers every (lat, lon), else a new grid around them with the known obstacles carried over."""
    if old is not None and all(old.ij(*p) for p in points):
        return old
    g = GridMap.around(points)
    for oid, poly in (old.obstacles if old else {}).items():
        g.add_obstacle(oid, poly)
    return g


def parse_polygon(s):
    """'lat,lon;lat,lon;...' -> [[lat, lon], ...] or None."""
    try:
        pts = [[float(v) for v in p.split(',')] for p in str(s).split(';') if p.strip()]
    except ValueError:
        return None
    ok = len(pts) >= 3 and all(len(p) == 2 and abs(p[0]) <= 90 and abs(p[1]) <= 180 for p in pts)
    return pts if ok and len(pts) <= 64 else None
