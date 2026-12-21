"""Strict, bounded local JSON UDP contract (both directions)."""
import json
import math

MAX_BYTES = 8192
KINDS = {"explore", "goto", "return_home", "hold"}
STATES = {"idle", "planning", "driving", "recovering", "waiting", "returning", "holding", "junction", "stalled", "reversing"}
REQUESTS = {"done", "stuck", "decide", "battery", "link_lost_returning", "error", "reverse"}


def number(v, low=-1e9, high=1e9):
    if type(v) not in (int, float) or not math.isfinite(v) or not low <= v <= high:
        raise ValueError("invalid number")


def integer(v, low=0):
    if type(v) is not int or not low <= v <= 2**63 - 1:
        raise ValueError("invalid integer")


def string(v):
    if not isinstance(v, str) or not v or len(v) > 512:
        raise ValueError("invalid string")


def coordinates(v, yaw=False):
    if not isinstance(v, dict):
        raise ValueError("invalid coordinates")
    for k in ("x", "y", "yaw") if yaw else ("x", "y"):
        number(v.get(k))


def validate(m):
    if not isinstance(m, dict) or type(m.get("v")) is not int or m["v"] != 1:
        raise ValueError("invalid contract version")
    kind = m.get("type")
    if kind == "task":
        string(m.get("task_id"))
        if m.get("kind") not in KINDS:
            raise ValueError("invalid task kind")
        number(m.get("speed_mps"), 0, 0.25)
        integer(m.get("expires_unix_ms"))
        if m["kind"] == "goto" or "goal" in m:
            coordinates(m.get("goal"))
            number(m["goal"].get("tol_m"), 0.05, 10)
        if "sector" in m:
            coordinates(m["sector"], True)
        if "max_time_s" in m:
            integer(m["max_time_s"], 1)
        if "outdoor" in m and type(m["outdoor"]) is not bool:
            raise ValueError("invalid outdoor flag")
    elif kind == "heartbeat":
        integer(m.get("unix_ms"))
    elif kind in ("stop", "reset_home"):
        pass
    elif kind == "set_home":  # edge -> nav: GPS-derived home in the current SLAM frame
        coordinates(m, "yaw" in m)
        integer(m.get("slam_session"))
    elif kind == "reverse":  # nav -> edge: robot-side reverse, no web round trip
        string(m.get("task_id"))
        integer(m.get("seq"), 1)
        number(m.get("distance_m"), 0.2, 3.0)
        if type(m.get("steer")) is not int or m["steer"] not in (-1, 0, 1):
            raise ValueError("invalid steer")
    elif kind == "reverse_result":  # edge -> nav
        string(m.get("task_id"))
        integer(m.get("seq"), 1)
        if m.get("status") not in ("done", "failed"):
            raise ValueError("invalid reverse status")
        number(m.get("travelled_m"), 0, 100)
        if "reason" in m:
            string(m["reason"])
    elif kind == "mission":
        string(m.get("task_id"))
        integer(m.get("seq"), 1)
        number(m.get("speed_mps"), 0.001, 0.25)
        points = m.get("waypoints")
        if not isinstance(points, list) or not 1 <= len(points) <= 5:
            raise ValueError("mission needs 1..5 waypoints")
        for point in points:
            coordinates(point)
    elif kind in ("progress", "request"):
        string(m.get("task_id"))
        coordinates(m.get("pose"), True)
        if kind == "progress":
            if m.get("state") not in STATES:
                raise ValueError("invalid state")
            path = m.get("path")
            if not isinstance(path, list) or len(path) > 50:
                raise ValueError("invalid path")
            for p in path:
                if not isinstance(p, list) or len(p) != 2:
                    raise ValueError("invalid path point")
                for v in p:
                    number(v)
            number(m.get("dist_left_m"), 0)
            integer(m.get("recoveries"))
            integer(m.get("unix_ms"))
            string(m.get("version"))
            if "junction_decision" in m:
                string(m["junction_decision"])
            if "goal" in m:
                coordinates(m["goal"])
            if "home" in m:
                coordinates(m["home"], True)
            if "slam_session" in m:
                integer(m["slam_session"])
        else:
            string(m.get("request_id"))
            string(m.get("reason"))
            if m.get("kind") not in REQUESTS:
                raise ValueError("invalid request kind")
            gaps = m.get("gaps", [])
            if not isinstance(gaps, list) or len(gaps) > 8:
                raise ValueError("invalid gaps")
            for g in gaps:
                if not isinstance(g, dict) or not isinstance(g.get("id"), str) or not 0 < len(g["id"]) <= 16 \
                        or not isinstance(g.get("reason"), str) or not 0 < len(g["reason"]) <= 64:
                    raise ValueError("invalid gap")
                for k in ("x", "y", "width_m", "dist_m"):
                    number(g.get(k))
            if "map" in m:
                if not isinstance(m["map"], dict):
                    raise ValueError("invalid map")
                for k in ("free_m2", "frontier_m", "min_x", "min_y", "max_x", "max_y"):
                    number(m["map"].get(k))
            options = m.get("options")
            if not isinstance(options, list) or len(options) > 16:
                raise ValueError("invalid options")
            for o in options:
                if not isinstance(o, dict):
                    raise ValueError("invalid option")
                string(o.get("id"))
                string(o.get("label"))
                number(o.get("cost"), 0)
    else:
        raise ValueError("invalid message type")
    return m


def encode(m):
    try:
        raw = json.dumps(validate(m), allow_nan=False, separators=(",", ":")).encode("utf-8")
    except (TypeError, OverflowError) as e:
        raise ValueError("invalid JSON value") from e
    if len(raw) > MAX_BYTES:
        raise ValueError("contract datagram too large")
    return raw


def _pairs(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("duplicate JSON key")
        result[key] = value
    return result


def decode(raw):
    if not isinstance(raw, bytes) or not 0 < len(raw) <= MAX_BYTES:
        raise ValueError("contract datagram size")
    try:
        message = json.loads(raw.decode("utf-8"), object_pairs_hook=_pairs,
                             parse_constant=lambda _: (_ for _ in ()).throw(ValueError("nonfinite JSON")))
        return validate(message)
    except (UnicodeError, TypeError, RecursionError) as e:
        raise ValueError("invalid contract JSON") from e
