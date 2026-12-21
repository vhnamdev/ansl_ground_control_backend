"""Waypoint patterns for the mission tools (lat/lon, local flat-earth around a centre: fine at search-area scale)."""
import math

M_PER_DEG = 111_320.0
MAX_POINTS = 60


def _offset(lat, lon, east, north):
    return [lat + north / M_PER_DEG, lon + east / (M_PER_DEG * math.cos(math.radians(lat)))]


def orbit(lat, lon, radius_m, laps=1, points=8):
    """`laps` circles of `points` waypoints around (lat, lon), counter-clockwise from north."""
    out = []
    for k in range(points * laps):
        a = 2 * math.pi * k / points
        out.append(_offset(lat, lon, radius_m * math.sin(a), radius_m * math.cos(a)))
    return out + [out[0]]


def spiral(lat, lon, radius_m, step_m):
    """Expanding square spiral (SAR pattern) from (lat, lon) out to about `radius_m`, legs grow by `step_m`."""
    out, e, n, leg = [_offset(lat, lon, 0, 0)], 0.0, 0.0, step_m
    dirs = ((0, 1), (1, 0), (0, -1), (-1, 0))
    k = 0
    while leg <= 2 * radius_m and len(out) < MAX_POINTS:
        de, dn = dirs[k % 4]
        e, n = e + de * leg, n + dn * leg
        out.append(_offset(lat, lon, e, n))
        if k % 2 == 1:
            leg += step_m
        k += 1
    return out


def loop(area, laps=1):
    """Patrol the polygon boundary `laps` times, closing the ring each lap."""
    ring = [list(p) for p in area]
    return (ring * laps + [ring[0]])[:MAX_POINTS]


def split_ring(area, parts):
    """Split the polygon boundary into `parts` contiguous vertex runs (each closes on its next vertex)."""
    ring = [list(p) for p in area]
    n = len(ring)
    cuts = [round(i * n / parts) for i in range(parts + 1)]
    return [ring[cuts[i]:cuts[i + 1]] + [ring[cuts[i + 1] % n]] for i in range(parts) if cuts[i + 1] > cuts[i]]
