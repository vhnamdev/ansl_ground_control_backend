"""Offline 20 Hz bicycle and ray-cast fixture runner. No ROS or network access."""
import argparse
import base64
from concurrent.futures import Future
from dataclasses import asdict
import json
import math
from pathlib import Path
import zlib
import time

import numpy as np

from core.follower import Follower
from core.contract import decode, encode
from core.grid import Frame, Grid, Pose, RADIUS, advance, wrap
from core.navigation import Navigator
from core.planner import plan

DT = 0.05
FIXTURES = Path(__file__).resolve().parents[3] / "frontend/tests-unit/fixtures/lab-maps-20261204.json"


def fixtures():
    result = []
    for m in json.loads(FIXTURES.read_text())["maps"]:
        cells = np.frombuffer(zlib.decompress(base64.b64decode(m["cells_zlib_b64"])), np.uint8).reshape(m["height"], m["width"])
        g = Grid(cells, m["resolution_m"], m["origin_x_m"], m["origin_y_m"])
        p = m["pose"]
        result.append((m["robot_id"], g, Pose(p["x_m"], p["y_m"], p["yaw_rad"])))
    return result


class Bicycle:
    def __init__(self, pose):
        self.pose, self.path_length, self.max_speed, self.max_curvature = pose, 0.0, 0.0, 0.0

    def step(self, command, frozen=False):
        speed = max(-0.15, min(0.25, command.speed))
        direction = 1 if speed >= 0 else -1
        curvature = direction*max(-1/RADIUS, min(1/RADIUS, wrap(command.heading-self.pose.yaw)/Follower.LOOKAHEAD))
        self.max_speed = max(self.max_speed, abs(speed))
        self.max_curvature = max(self.max_curvature, abs(curvature))
        if not frozen:
            self.pose = advance(self.pose, curvature, speed*DT)
            self.path_length += abs(speed)*DT
        return self.pose


class Sensor:
    """360-degree ideal ray sensor; recorded unknown is unobserved, not invented floor."""
    def __init__(self, truth, range_m=3.5):
        self.truth, self.range = truth, range_m
        self.cells = np.zeros_like(truth.cells)
        self.grid = None

    def scan(self, pose):
        g = self.truth
        angles = np.arange(0, 2*math.pi, math.pi/360)
        active = np.ones(len(angles), dtype=bool)
        cs, ss = np.cos(angles), np.sin(angles)
        for d in np.arange(0, self.range+g.res/2, g.res/2):
            i = np.floor((pose.x+d*cs-g.ox)/g.res).astype(int)
            j = np.floor((pose.y+d*ss-g.oy)/g.res).astype(int)
            active &= (i >= 0) & (i < g.w) & (j >= 0) & (j < g.h)
            a = np.flatnonzero(active)
            values = g.cells[j[a], i[a]]
            self.cells[j[a], i[a]] = values
            active[a[values != 1]] = False
        if self.grid is None or not np.array_equal(self.grid.cells, self.cells):
            self.grid = Grid(self.cells, g.res, g.ox, g.oy)
        return self.grid

    def coverage(self, sector):
        g = self.truth
        yy, xx = np.indices(g.cells.shape)
        mask = ((g.cells == 1) & ((g.ox+(xx+0.5)*g.res-sector.x)*math.cos(sector.yaw) +
                                 (g.oy+(yy+0.5)*g.res-sector.y)*math.sin(sector.yaw) >= 0.3))
        return float(np.count_nonzero((self.cells == 1) & mask)/max(1, np.count_nonzero(mask))*100)


def task(kind, now=0, **extra):
    return {"v": 1, "type": "task", "task_id": kind, "kind": kind, "speed_mps": 0.25,
            "expires_unix_ms": int((now+3600)*1000), **extra}


class DeterministicExecutor:
    """Run queued work between simulated ticks, without scheduling wall-clock races."""
    def __init__(self):
        self.pending = []

    def submit(self, fn, *args):
        future = Future()
        self.pending.append((future, fn, args))
        return future

    def run_pending(self):
        pending, self.pending = self.pending, []
        for future, fn, args in pending:
            if future.set_running_or_notify_cancel():
                future.set_result(fn(*args))


def episode(truth, start, max_seconds=900):
    plan_times, tick_times = [], []
    def measured_plan(*args, **kwargs):
        began = time.perf_counter()
        result = plan(*args, **kwargs)
        elapsed = time.perf_counter()-began
        plan_times.append(elapsed*1000)
        if elapsed > 0.35:
            raise AssertionError(f"plan exceeded bounded call: {elapsed:.3f} s")
        return result
    executor = DeterministicExecutor()
    nav, robot, sensor = Navigator(explore_mode="guided", carrot=False, planner=measured_plan, executor=executor), Bicycle(start), Sensor(truth)
    def timings():
        if plan_times and np.percentile(plan_times, 95) > 300:
            raise AssertionError("plan exceeded 300 ms p95")
        if np.percentile(tick_times, 99) > 5:
            raise AssertionError("tick exceeded 5 ms p99")
        return {"plan_p50_ms": round(float(np.percentile(plan_times, 50)), 3) if plan_times else 0,
                "plan_p95_ms": round(float(np.percentile(plan_times, 95)), 3) if plan_times else 0,
                "tick_p99_ms": round(float(np.percentile(tick_times, 99)), 3),
                "plan_calls": len(plan_times)}
    grid = sensor.scan(start)
    initial_coverage = sensor.coverage(start)
    nav.update_pose(start, 0)
    nav.update_map(Frame(1, start, grid), 0)
    nav.receive(task("explore", sector=asdict(start)), 0, 0)
    phase, explored_at, seq, recovery_count, frontier_count = "explore", None, 1, 0, None
    for step in range(int(max_seconds/DT)):
        now = step*DT
        executor.run_pending()
        if step % 4 == 0:
            grid, seq = sensor.scan(robot.pose), seq+1
        nav.update_pose(robot.pose, now)
        nav.update_map(Frame(seq, robot.pose, grid), now)
        nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(now*1000)}, now, int(now*1000))
        began = time.perf_counter()
        command = nav.tick(now, int(now*1000))
        tick_times.append((time.perf_counter()-began)*1000)
        for message in nav.messages(now, int(now*1000)):
            if decode(encode(message)) != message:
                raise AssertionError("navigation contract round-trip failed")
        robot.step(command)
        if truth.check(robot.pose, 0, unknown=True) < 0:
            raise AssertionError(f"simulated body collision at {robot.pose}")
        if phase == "explore" and nav.request and nav.request["kind"] == "decide":
            from core.frontier import select_frontiers
            frontier_count = len(select_frontiers(grid, robot.pose, start, nav.visited))
            recovery_count += nav.recoveries
            explored_at, phase = now, "home"
            nav.receive(task("return_home", now), now, int(now*1000))
        if (phase == "home" or nav.link_return) and nav.state == "holding":
            return {**timings(), "coverage_pct": round(sensor.coverage(start), 2), "path_length_m": round(robot.path_length, 3),
                    "initial_coverage_pct": round(initial_coverage, 2),
                    "recoveries": recovery_count+nav.recoveries, "home_error_m": round(math.dist(robot.pose.xy(), start.xy()), 3),
                    "elapsed_s": round(now, 2), "explored_at_s": explored_at,
                    "remaining_targets": frontier_count,
                    "max_speed_mps": robot.max_speed, "max_curvature": robot.max_curvature,
                    "state": nav.state, "request": nav.request["kind"] if nav.request else None}
        if nav.request and nav.request["kind"] in ("stuck", "error"):
            return {**timings(), "state": nav.state, "request": nav.request["kind"], "pose": asdict(robot.pose),
                    "elapsed_s": now, "coverage_pct": sensor.coverage(start), "initial_coverage_pct": initial_coverage,
                    "path_length_m": robot.path_length,
                    "recoveries": nav.recoveries, "home_error_m": math.dist(robot.pose.xy(), start.xy()),
                    "max_speed_mps": robot.max_speed, "max_curvature": robot.max_curvature}
    return {**timings(), "state": "timeout", "pose": asdict(robot.pose), "coverage_pct": sensor.coverage(start),
            "path_length_m": robot.path_length, "recoveries": nav.recoveries,
            "home_error_m": math.dist(robot.pose.xy(), start.xy())}


def doorway_room():
    """5 x 6 m room, start near the west wall; a 1.6 m doorway in that wall leads to a 3.5 m dead-end hall (behind the start sector)."""
    c = np.full((100, 120), 2, np.uint8)
    c[20:80, 40:90] = 1
    c[42:58, 5:40] = 1
    return Grid(c, 0.1, 0.0, 0.0), Pose(5.5, 5.0, 0.0)


def doorway(max_seconds=900, quiet=False):
    """explore -> decide(gaps) -> goto first gap (tol 0.2) -> explore from there -> return_home."""
    truth, start = doorway_room()
    executor = DeterministicExecutor()
    nav, robot, sensor = Navigator(explore_mode="guided", carrot=False, executor=executor), Bicycle(start), Sensor(truth)
    nav.update_pose(start, 0)
    nav.update_map(Frame(1, start, sensor.scan(start)), 0)
    nav.receive(task("explore", sector=asdict(start)), 0, 0)
    phase, seq, grid, log, gap = "explore", 1, sensor.grid, [], None
    def show(m, now):
        log.append(m)
        if not quiet:
            print(f"t={now:6.1f}s {m['kind']:9s} {m['reason']}", json.dumps({k: m[k] for k in ("gaps", "map") if k in m}), flush=True)
    for step in range(int(max_seconds/DT)):
        now = step*DT
        executor.run_pending()
        if step % 4 == 0:
            grid, seq = sensor.scan(robot.pose), seq+1
        nav.update_pose(robot.pose, now)
        nav.update_map(Frame(seq, robot.pose, grid), now)
        nav.receive({"v": 1, "type": "heartbeat", "unix_ms": int(now*1000)}, now, int(now*1000))
        command = nav.tick(now, int(now*1000))
        sent = nav.messages(now, int(now*1000))
        robot.step(command)
        if truth.check(robot.pose, 0, unknown=True) < 0:
            raise AssertionError(f"simulated body collision at {robot.pose}")
        req = next((m for m in sent if m["type"] == "request"), None)
        if req is None or (log and log[-1]["request_id"] == req["request_id"]):
            continue
        show(decode(encode(req)), now)
        if req["kind"] == "decide" and phase == "explore":
            gap = next((g for g in req.get("gaps", []) if g["reason"] == "outside sector"), None)  # the doorway behind the start
            nav.receive(task("goto", now, goal={"x": gap["x"], "y": gap["y"], "tol_m": 0.2}) if gap else task("return_home", now), now, int(now*1000))
            phase = "goto" if gap else "home"
        elif req["kind"] == "done" and phase == "goto":
            phase = "explore2"
            nav.receive(task("explore", now, sector=asdict(robot.pose)), now, int(now*1000))
        elif req["kind"] == "decide" and phase == "explore2":
            phase = "home"
            nav.receive(task("return_home", now), now, int(now*1000))
        elif req["kind"] == "done" and phase == "home":
            err = math.dist(robot.pose.xy(), start.xy())
            if not quiet:
                print(f"home error {err:.3f} m at t={now:.1f}s")
            return {"requests": log, "gap": gap, "home_error_m": err}
        elif req["kind"] in ("stuck", "error"):
            break
    return {"requests": log, "gap": gap, "home_error_m": math.dist(robot.pose.xy(), start.xy()), "failed": True}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--max-seconds", type=int, default=900)
    parser.add_argument("--scenario", choices=("fixtures", "doorway"), default="fixtures")
    args = parser.parse_args()
    if args.scenario == "doorway":
        doorway(args.max_seconds)
        return
    for name, grid, pose in fixtures():
        print(json.dumps({"map": name, **episode(grid, pose, args.max_seconds)}), flush=True)


if __name__ == "__main__":
    main()
