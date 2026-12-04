"""Geometry and ETA. Targets are 'detection:<id>' or 'point:<lat>,<lon>'."""
import math

from .registry import ToolError

R_EARTH = 6371000.0


def haversine(a_lat, a_lon, b_lat, b_lon):
    p1, p2 = math.radians(a_lat), math.radians(b_lat)
    h = math.sin((p2 - p1) / 2) ** 2 + math.cos(p1) * math.cos(p2) * math.sin(math.radians(b_lon - a_lon) / 2) ** 2
    return 2 * R_EARTH * math.asin(math.sqrt(h))


def resolve_target(st, target):
    """-> {id, lat, lon, label}. Raises ToolError('bad_target')."""
    kind, _, val = str(target).partition(':')
    if kind == 'detection':
        d = next((d for d in st.detections if str(d['id']) == val), None)
        if d is None:
            raise ToolError('bad_target', f'unknown detection {val}')
        return dict(id=str(d['id']), lat=d['lat'], lon=d['lon'], label=d.get('label', ''))
    if kind == 'point':
        try:
            lat, lon = (float(x) for x in val.split(','))
        except ValueError:
            raise ToolError('bad_target', 'bad point')
        if abs(lat) > 90 or abs(lon) > 180:
            raise ToolError('bad_target', 'point out of range')
        return dict(id=f'point:{lat},{lon}', lat=lat, lon=lon, label='')
    raise ToolError('bad_target', 'target must be detection:<id> or point:<lat>,<lon>')


def eta(st, robot, lat, lon):
    """-> (distance_m, eta_s); None when the robot has no position."""
    if robot.get('lat') is None or robot.get('lon') is None:
        return None
    d = haversine(robot['lat'], robot['lon'], lat, lon)
    return d, d / st.cfg.speeds.get(robot['vehicle_type'], 1.0)


def _proj(poly):
    lat0 = sum(p[0] for p in poly) / len(poly)
    k = math.cos(math.radians(lat0))
    return [((p[1]) * k * math.pi / 180 * R_EARTH, p[0] * math.pi / 180 * R_EARTH) for p in poly]


def area_m2(poly):
    q = _proj(poly)
    return abs(sum(q[i][0] * q[i - 1][1] - q[i - 1][0] * q[i][1] for i in range(len(q)))) / 2


def centroid(poly):
    return sum(p[0] for p in poly) / len(poly), sum(p[1] for p in poly) / len(poly)


def square(lat, lon, half_m):
    """Square polygon [[lat, lon] x4] of half side half_m around a point."""
    dla = math.degrees(half_m / R_EARTH)
    dlo = dla / math.cos(math.radians(lat))
    return [[lat - dla, lon - dlo], [lat - dla, lon + dlo], [lat + dla, lon + dlo], [lat + dla, lon - dlo]]


def bbox(poly):
    la, lo = [p[0] for p in poly], [p[1] for p in poly]
    return min(la), min(lo), max(la), max(lo)


def _clip(poly, c, keep_ge):
    out = []
    for i, p in enumerate(poly):
        q = poly[i - 1]
        pin, qin = (p[1] >= c, q[1] >= c) if keep_ge else (p[1] <= c, q[1] <= c)
        if pin != qin:
            t = (c - q[1]) / (p[1] - q[1])
            out.append([q[0] + t * (p[0] - q[0]), c])
        if pin:
            out.append([p[0], p[1]])
    return out


def split_strips(poly, n):
    """n equal-width strips by longitude across the bbox, each clipped to the polygon (Sutherland-Hodgman).
    shortcut: exact for convex areas; a concave area can give a strip with zero-width bridges, upgrade then."""
    _, lo, _, hi = bbox(poly)
    out = []
    for i in range(n):
        a, b = lo + (hi - lo) * i / n, lo + (hi - lo) * (i + 1) / n
        s = _clip(_clip([list(p) for p in poly], a, True), b, False)
        if len(s) >= 3 and area_m2(s) > 1.0:
            out.append(s)
    return out
