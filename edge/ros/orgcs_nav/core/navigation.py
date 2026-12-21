"""Task, recovery and watchdog state machines. All clocks are supplied by callers."""
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from dataclasses import asdict, replace
import math
import logging
import uuid

import numpy as np

from . import VERSION
from .contract import validate
from .follower import Command, Follower
from .frontier import Target, in_sector, select_frontiers
from .gaps import find_gaps, map_summary
from .grid import HALF_LENGTH, HALF_WIDTH, RADIUS, Pose
from .junction import LOOKAHEAD, decide, detect_junction, free_length
from .planner import plan, reverse_out

MAP_PAD_CELLS = 30  # 3 m of unknown around the mapper's known window
# Far exploration targets must prove a route home through known space.
RETURN_CHECK_M = 3.0
PARTIAL_MIN_M = 0.5  # shortest worthwhile partial approach toward an unreachable frontier
CARROT_STEP = 2.0  # m between chained explore waypoints
CARROT_LOOKAHEAD = 0.7  # m: chain the next waypoint before reaching the current one
PLAN_RETRIES = 6  # failed searches (0.5 s apart) before a recovery
STALE_GRACE_S = 2.0  # pose/map gap tolerated (holding still) before an error request
MAP_STALE_S = 1.5  # map (1 Hz) may be this old; pose must stay < 0.5 s
REVERSE_M = 2.0  # robot-side reverse distance (owner 2026-12-11: "it got in, it can back out")
REVERSE_WAIT_S = 20.0  # edge reverse is capped at 12 s; no result by now means the edge is gone
REVERSE_STREAK = 3  # consecutive reverses without progress before asking the coordinator
HOME_WAIT_S = 10.0  # GPS profile: time the edge gets to send set_home after a SLAM restart
DECIDE_RETRIES = 5  # target searches (1 s apart) before asking the coordinator
CORNER_SIDE_M = 2.0  # known free beside the robot that makes a side "clearly open" at a corner


class Navigator:
    """Nonblocking by default; synchronous=True is for deterministic unit tests."""
    def __init__(self, link_loss_s=15.0, planner=plan, executor=None, synchronous=False, allow_reverse=True,
                 junction_dwell_s=4.0, carrot=True, explore_mode="mission"):
        if not math.isfinite(link_loss_s) or link_loss_s <= 0:
            raise ValueError("invalid link_loss_s")
        if not math.isfinite(junction_dwell_s) or not 3 <= junction_dwell_s <= 5:
            raise ValueError("junction_dwell_s must be in [3, 5]")
        if explore_mode not in ("mission", "guided"):
            raise ValueError("explore_mode must be mission or guided")
        self.explore_mode = explore_mode
        self.outdoor, self.home_wait_until = False, None
        self.mission, self.mission_seq = None, 0
        self.bad_since, self.mission_reached = None, set()
        self.speed = 0.25  # measured m/s (EMA of pose displacement); starts at the onboard nav speed
        self.mission_at = self.last_mission_send = -math.inf
        self.mission_progress = None
        self.mission_short = False
        self.close_ref = None
        self.gap_job = None
        self.mission_decision = None
        self.blocked_since = None
        self.trail = []
        self.junction_dwell_s = junction_dwell_s
        # Owner 2026-12-05: explore = virtual waypoint 2 m ahead, chained every 2 m; straight first, then a
        # side, then a short reverse. Replaces frontier selection (which made the robot sway).
        self.carrot = carrot
        self.carrot_h, self.carrot_wp, self.carrot_mode = None, None, "straight"
        self.carrot_skip_straight = False
        self.handled_junctions = []
        self.junction = self.junction_future = self.junction_bias = None
        self.junction_at = self.last_junction_scan = -math.inf
        self.junction_decision = None
        self.link_loss_s, self.planner = link_loss_s, planner
        self.allow_reverse = allow_reverse
        self.plan_failures, self.retry_at = 0, -math.inf
        self.empty_count, self.stale_since, self.stale_error = 0, None, False
        self.executor = executor if executor is not None else (None if synchronous else ThreadPoolExecutor(
            max_workers=1, thread_name_prefix="nav-plan"))
        self.planning = None
        self.pose, self.grid, self.home = None, None, None
        self.raw_grid = None
        self.pose_at = self.map_at = self.heartbeat_at = -math.inf
        self.map_dirty = False
        self.session, self.last_seq, self.pose_stamp = 0, None, None
        self.task, self.request = None, None
        self.state, self.goal, self.path = "idle", None, None
        self.follower = Follower()
        self.recoveries, self.reversing = 0, None
        self.reverse, self.reverse_seq, self.reverse_streak, self.reverse_origin = None, 0, 0, None
        self.recovery_motion_at = None
        self.history = deque()
        self.visited = []
        self.parked_at, self.parked_distance = None, 0.0
        self.last_plan = self.last_progress = self.last_request = -math.inf
        self.task_at, self.link_return = 0.0, False
        self.command = Command()

    def neutral(self):
        self.command = Command(self.pose.yaw if self.pose else 0.0, 0.0)
        return self.command

    def _clear_path(self):
        if self.planning is not None:
            self.planning.cancel()
        self.planning = None
        self.path = None
        self.mission = None
        self.mission_progress = None
        self.last_progress = -math.inf
        self.follower.join(None)
        self.history.clear()
        self.reversing = None
        self.reverse = None
        self.neutral()

    def _ask(self, kind, reason, hold=True, extra=None):
        if self.request is None or self.request["kind"] != kind:
            self.request = {"v": 1, "type": "request", "request_id": uuid.uuid4().hex,
                            "task_id": self.task["task_id"] if self.task else "idle", "kind": kind,
                            "reason": reason, "pose": asdict(self.pose or Pose(0, 0, 0)), "options": [], **(extra or {})}
            self.last_request = -math.inf
        if hold:
            self._clear_junction()
            self.state = "waiting"
            self._clear_path()

    def _arrival(self, now, kind, goal, mission):
        """Reason string when a goto/return_home goal counts as reached, else None."""
        d = math.dist(self.pose.xy(), goal)
        if kind == "return_home":
            return "Home reached" if d <= (0.5 if mission else 0.4) else None
        tol = self.task["goal"]["tol_m"]
        precise = tol <= 0.25  # gap checks: PX4's 0.5 m acceptance radius is not enough
        if d <= (tol if precise or not mission else max(tol, 0.5)):
            return "Goal reached"
        if precise and d <= 0.5:
            if self.close_ref is None or math.dist(self.pose.xy(), self.close_ref[1]) >= 0.05:
                self.close_ref = (now, self.pose.xy())
            elif now-self.close_ref[0] >= 5:
                return f"Goal reached (close, d={d:.2f}m)"
        else:
            self.close_ref = None
        return None

    @staticmethod
    def _decide_payload(grid, pose, home, task, visited):
        sector = Pose(**task["sector"]) if "sector" in task else home
        def reason(xy):
            if not in_sector(*xy, sector):
                return "outside sector"
            if min((math.dist(xy, p) for p in visited), default=math.inf) < 0.6:
                return "visited"
            return "unexplored"  # route / return-route causes need a planner call per gap: not worth it
        return {"gaps": [{"id": g.id, "x": round(g.x, 3), "y": round(g.y, 3), "width_m": g.width_m,
                          "dist_m": g.dist_m, "reason": g.reason} for g in find_gaps(grid, pose, reason)],
                "map": {k: float(v) for k, v in map_summary(grid).items()}}

    def session_changed(self, now=None):
        self.session += 1
        self._clear_junction(clear_decision=True)
        self.handled_junctions.clear()
        self.grid, self.raw_grid, self.home, self.last_seq = None, None, None, None
        self.trail.clear()
        self.map_at = -math.inf
        driving = self.state in ("planning", "driving", "returning", "recovering", "junction", "reversing")
        waiting = self.home_wait_until is not None and self.state == "stalled"  # a second restart extends the wait
        if (now is not None and self.outdoor and self.task is not None and not self.link_return and
                self.request is None and (driving or waiting)):
            logging.getLogger(__name__).info("SLAM restarted; waiting for GPS home")
            self.home_wait_until = now+HOME_WAIT_S
            self._clear_junction()
            self._clear_path()
            self.state = "stalled"  # edge holds on stalled; set_home resumes planning
            return
        self._ask("error", "SLAM session changed; home and map discarded")

    def update_pose(self, pose, now, stamp=None):
        if not all(math.isfinite(v) for v in (pose.x, pose.y, pose.yaw)):
            return
        if stamp is not None and self.pose_stamp is not None and stamp < self.pose_stamp-1:
            self.session_changed(now)
        if self.pose is not None and self.parked_at is not None:
            self.parked_distance += math.dist(self.pose.xy(), pose.xy())
        if self.pose is not None and 0.05 <= now-self.pose_at <= 1.0:   # stale or teleport samples are skipped
            v = math.dist(self.pose.xy(), pose.xy())/(now-self.pose_at)
            if v <= 3.0:
                self.speed += 0.3*(v-self.speed)
        self.pose, self.pose_at = pose, now
        if stamp is not None:
            self.pose_stamp = stamp

    def update_map(self, frame, now):
        if self.last_seq is not None and frame.seq < self.last_seq:
            # A backwards full sequence is the OLM2 session marker. Duplicate
            # same-session pose frames are mapper liveness, not new maps.
            self.session_changed(now)
        self.last_seq, self.map_at = frame.seq, now
        if frame.grid is not None and frame.grid is not self.raw_grid:
            self.raw_grid = frame.grid
            self.grid = frame.grid.padded(MAP_PAD_CELLS)
            if self.pose is not None and self.grid.check(self.pose, 0.0, unknown=True) < 0:
                self.grid = self.grid.cleared_footprint(self.pose)  # own-body cells next to a wall
            self.map_dirty = True

    def receive(self, message, now, unix_ms):
        m = validate(message)
        kind = m["type"]
        if kind == "heartbeat":
            self.heartbeat_at = now
        elif kind == "reverse_result":
            self._reverse_result(m, now)
        elif kind == "reset_home":
            self.home = None
            self.trail.clear()
        elif kind == "set_home":
            # Only the SLAM session the edge computed it for: a stale frame would put home in the wrong place.
            if m["slam_session"] == self.session and self.home is None:
                self.home = Pose(m["x"], m["y"], m.get("yaw", self.pose.yaw if self.pose else 0.0))
                self.trail.clear()
                if (self.home_wait_until is not None and self.task is not None and self.state == "stalled"
                        and self.request is None):
                    self.state, self.last_plan = "planning", -math.inf
                self.home_wait_until = None
        elif kind == "stop":
            self._clear_junction(clear_decision=True)
            self.task, self.request, self.link_return = None, None, False
            self.goal = None
            self.state = "idle"
            self._clear_path()
        elif kind == "task":
            self._clear_junction(clear_decision=True)
            self._clear_path()
            self.request, self.link_return = None, False
            self.task = dict(m)
            self.outdoor, self.home_wait_until = bool(m.get("outdoor")), None
            self.task_at = now
            self.recoveries, self.visited = 0, []
            self.reverse_streak = 0
            self.close_ref = self.gap_job = None
            self.carrot_skip_straight = False
            self.parked_at, self.parked_distance = self.pose, 0.0
            self.last_plan = -math.inf
            self.goal = None
            if self.home is None and self.pose is not None:
                self.home = self.pose
            if m["kind"] == "explore" and self.pose is not None:
                self._carrot_reset(self.pose.yaw)
            self.state = "holding" if m["kind"] == "hold" else "planning"
            if m["expires_unix_ms"] <= unix_ms:
                self._ask("decide", "Task expired; holding")

    def _carrot_reset(self, heading):
        self.carrot_h, self.carrot_mode = heading, "straight"
        self.carrot_base = heading  # corridor alignment stays within ±20° of this
        self.carrot_wp = (self.pose.x + CARROT_STEP*math.cos(heading), self.pose.y + CARROT_STEP*math.sin(heading))

    @staticmethod
    def _carrot_compute(planner, grid, pose, carrot, parked, lookahead=3.0):
        """Straight waypoint first; else the more open side; else a short reverse waypoint."""
        heading, wp, mode = carrot
        def offset(fwd, lat, yaw):
            return (pose.x + fwd*math.cos(yaw) - lat*math.sin(yaw), pose.y + fwd*math.sin(yaw) + lat*math.cos(yaw))
        path = None if mode == "skip" else planner(grid, pose, wp, 0.4, parked, max_expansions=800, reverse_fallback=False)
        if path:
            path.carrot = (heading, "straight")
            return path, wp, False
        # Keep going straight past a small obstacle (chair leg, map speck): nudge sideways or shorten.
        for fwd, lat in (() if mode == "skip" else ((2.0, 0.4), (2.0, -0.4), (1.2, 0.0), (1.2, 0.4), (1.2, -0.4))):
            goal = (pose.x + fwd*math.cos(heading) - lat*math.sin(heading),
                    pose.y + fwd*math.sin(heading) + lat*math.cos(heading))
            path = planner(grid, pose, goal, 0.35, parked, max_expansions=500, reverse_fallback=False)
            if path:
                path.carrot = (heading, "straight")
                return path, goal, False
        sides = sorted(((free_length(grid, pose, heading + s*math.pi/2, limit=lookahead), s) for s in (1, -1)), reverse=True)
        for free, side in sides:
            if free < 1.2:
                continue  # wall right beside: not a side opening
            new_h = heading + side*math.pi/2
            lateral = max(0.8, min(CARROT_STEP, free - 0.6))  # stay in front of the side wall
            for fwd in (1.2, 0.6):  # a car turns into a side opening; it cannot slide sideways
                goal = offset(fwd, side*lateral, heading)
                path = planner(grid, pose, goal, 0.5, parked, max_expansions=800)
                if path:
                    path.carrot = (math.atan2(math.sin(new_h), math.cos(new_h)), "side")
                    return path, goal, False
        goal = offset(-1.0, 0.0, pose.yaw)
        path = planner(grid, pose, goal, 0.3, parked, max_expansions=500)
        if path:
            path.carrot = (heading, "reverse")
            return path, goal, False
        return None, None, False

    @staticmethod
    def _mission_compute(planner, grid, pose, heading, skip, parked=False, parked_offset=0.0, base=None, outdoor=False):
        # Reuse carrot decisions, but PF/CA alone drive the resulting goals.
        def forward(grid, pose, goal, tolerance, parked, **kwargs):
            kwargs.pop("reverse_fallback", None)
            ray = math.atan2(goal[1]-pose.y, goal[0]-pose.x)
            if math.dist(pose.xy(), goal) > free_length(grid, pose, ray, limit=8.0)-0.6+1e-6:
                return None
            if parked and parked_offset:
                kwargs["parked_offset"] = parked_offset
            return planner(grid, pose, goal, tolerance, parked, allow_reverse=False, **kwargs)
        # Corridor alignment: the start yaw is rarely the corridor axis, and in a 1.3 m corridor a few
        # degrees put the 2.6 m straight ray into a wall. Take the longest free ray within ±20°
        # (smallest turn on ties), only when straight is short; 0.3 m of gain is needed so map noise cannot swing it.
        # Bounded to ±20° of the base heading (start or last side turn): unbounded, each decision
        # re-based on the last and two robots side by side spiralled ~50° off (2026-12-06).
        base = heading if base is None else base
        here = free_length(grid, pose, heading, limit=8.0)
        best = max((free_length(grid, pose, base+math.radians(d), limit=8.0),
                    -abs(math.atan2(math.sin(base+math.radians(d)-heading), math.cos(base+math.radians(d)-heading))),
                    d) for d in range(-20, 21, 5))
        if here < 4.0 and best[0] >= here + 0.3:  # open space: keep the operator's straight
            heading = math.atan2(math.sin(base+math.radians(best[2])), math.cos(base+math.radians(best[2])))
        # Corner, not dead end: when the 2 m step no longer fits but a side is clearly open, turn now while the
        # car still has room, instead of creeping 1.2/0.8 m further in (ugv-202 drove into a corner, 2026-12-18).
        path = None
        if (not skip and free_length(grid, pose, heading, limit=8.0, unknown_ok=outdoor) < CARROT_STEP + 0.6
                and max(free_length(grid, pose, heading + s*math.pi/2, limit=8.0) for s in (1, -1)) >= CORNER_SIDE_M):
            path, goal, _ = Navigator._carrot_compute(forward, grid, pose, (heading, None, "skip"), parked, lookahead=8.0)
            if path is not None and path.carrot[1] != "side":
                path = None
            step = CARROT_STEP
        # A cluttered room rarely has 2.6 m free: before declaring "blocked" try 1.2 m, then 0.8 m steps.
        for step in (() if path is not None else (CARROT_STEP, 1.2, 0.8)):
            wp = (pose.x + step*math.cos(heading), pose.y + step*math.sin(heading))
            path, goal, _ = Navigator._carrot_compute(forward, grid, pose, (heading, wp, "skip" if skip else "straight"), parked, lookahead=8.0)
            if path is not None and path.carrot[1] != "reverse":
                break
        else:
            if path is None or path.carrot[1] == "reverse":
                return None
        new_h, mode = path.carrot
        points = [goal]
        end = Pose(*goal, new_h)
        # Up to 5 points (<= 10 m from the robot, inside the edge's 12 m bound): each upload restarts PX4's mission.
        length = min(free_length(grid, end, new_h, limit=10.0, unknown_ok=outdoor)-0.6, 10.0-math.dist(pose.xy(), goal))
        if step < CARROT_STEP:
            length = 0  # short step: one point, no extension beyond the free ray
        for n in range(1, 5):  # contract and edge cap a mission at 5 points
            if n*CARROT_STEP > length:
                break
            points.append((end.x + n*CARROT_STEP*math.cos(new_h), end.y + n*CARROT_STEP*math.sin(new_h)))
        dx, dy = goal[0]-pose.x, goal[1]-pose.y
        decision = (mode, round(dx*math.cos(heading)+dy*math.sin(heading), 1),
                    round(-dx*math.sin(heading)+dy*math.cos(heading), 1))
        return points, new_h, mode, decision

    @staticmethod
    def _reverse_steer(grid, pose):
        """Web sign: +1 = wheels left, so backing up swings the nose right. Toward the more open side."""
        left, right = (free_length(grid, pose, pose.yaw + s*math.pi/2, limit=3.0) for s in (1, -1))
        steer = -1 if left >= right else 1
        # The tail swings toward the wheel side: back up straight if that side is tight at the rear.
        tail = Pose(pose.x - 0.35*math.cos(pose.yaw), pose.y - 0.35*math.sin(pose.yaw), pose.yaw)
        return 0 if free_length(grid, tail, pose.yaw - steer*math.pi/2, limit=1.0) < 0.35 else steer

    def _start_reverse(self, now):
        # Light rear check on the own map: only occupied cells block (the robot came through unknown), from the body's rear.
        pose = self.pose
        rear = Pose(pose.x - HALF_LENGTH*math.cos(pose.yaw), pose.y - HALF_LENGTH*math.sin(pose.yaw), pose.yaw)
        free = free_length(self.grid, rear, pose.yaw + math.pi, limit=REVERSE_M + 0.4, unknown_ok=True)
        distance = min(REVERSE_M, free - 0.4)
        if distance < 0.5:
            self._ask("stuck", f"Blocked ahead and behind (rear free {free:.1f} m)")
            return
        steer = self._reverse_steer(self.grid, self.pose)
        self._clear_path()
        self.reverse_seq += 1
        self.reverse = {"seq": self.reverse_seq, "steer": steer, "at": now, "sent": -math.inf, "distance": distance}
        self.state = "reversing"

    def _reverse_result(self, m, now):
        r = self.reverse
        if r is None or m["seq"] != r["seq"] or not self.task or m["task_id"] != self.task["task_id"]:
            return
        if m["status"] != "done":
            self._ask("stuck", f"Onboard reverse failed: {m.get('reason', 'unknown')}")
            return
        self.reverse, self.state = None, "planning"
        self.reverse_streak += 1
        self.reverse_origin = self.pose.xy() if self.pose else None
        self.carrot_skip_straight = True  # straight was blocked here: turn toward the open side
        self.mission_at = -math.inf

    def _mission_tick(self, now, kind):
        if self.reverse is not None:
            if now - self.reverse["at"] >= REVERSE_WAIT_S:
                self._ask("stuck", "Onboard reverse got no result from the edge")
            return self.command
        if self.reverse_streak and self.reverse_origin and math.dist(self.pose.xy(), self.reverse_origin) >= 1.0:
            self.reverse_streak = 0  # driving on after the last reverse counts as progress
        if kind != "return_home" and (not self.trail or math.dist(self.pose.xy(), self.trail[-1]) >= 0.5):
            self.trail.append(self.pose.xy())
        goal_reason = None
        if kind != "explore":
            goal = self.home.xy() if kind == "return_home" else (self.task["goal"]["x"], self.task["goal"]["y"])
            goal_reason = self._arrival(now, kind, goal, True)
        if self.mission is not None and goal_reason is None:
            if self.mission_progress is None or math.dist(self.pose.xy(), self.mission_progress[1]) >= 0.05:
                self.mission_progress = (now, self.pose.xy())
            elif now-self.mission_progress[0] >= 6:
                if kind != "explore":
                    self._ask("stuck", "No 5 cm progress in 6 s on the goal/home mission")
                    return self.command
                self.carrot_skip_straight = True
                self.recoveries += 1
                self._clear_path()
                self.mission_at = -math.inf
        if kind != "explore":
            goal = self.home.xy() if kind == "return_home" else (self.task["goal"]["x"], self.task["goal"]["y"])
            if goal_reason:
                self._clear_path()
                self.state = "holding"
                if not self.link_return:
                    self._ask("done", goal_reason, hold=False)
                return self.command
            if self.mission is None:
                route = list(reversed(self.trail)) if kind == "return_home" else []
                route = [p for p in route if math.dist(self.pose.xy(), p) > 0.5 and p != goal]
                self.return_route = route + [goal]
            while len(self.return_route) > 1 and math.dist(self.pose.xy(), self.return_route[0]) < 1.0:
                self.return_route.pop(0)
            points = []
            for p in self.return_route:
                start = points[-1] if points else self.pose.xy()
                d = math.dist(start, p)
                # Keep each uploaded point inside the edge's 12 m robot-relative bound.
                if math.dist(self.pose.xy(), p) > 10:
                    p = (start[0]+(p[0]-start[0])*min(1, 2/max(d, 1e-6)),
                         start[1]+(p[1]-start[1])*min(1, 2/max(d, 1e-6)))
                points.append(p)
                if len(points) == 4 or p != self.return_route[len(points)-1]:
                    break
            if self.mission is None or (now-self.mission_at >= 0.8 and self._mission_needs_extension()):
                self._set_mission(points, now)
            self.state = "returning" if kind == "return_home" else "driving"
            return self.command
        if self.carrot_h is None:
            self._carrot_reset(self.pose.yaw)
        # Finish the first side entry before treating its new heading as straight.
        if self.mission and self.carrot_mode == "side" and math.dist(self.pose.xy(), self.carrot_wp) > 0.8:
            return self.command
        if self.planning is None:
            if now-self.mission_at < 0.8:
                return self.command
            args = (self.planner, self.grid, self.pose, self.carrot_h, self.carrot_skip_straight,
                    self.parked_at is not None and self.parked_distance < 0.4, self.parked_distance,
                    getattr(self, "carrot_base", self.carrot_h), bool(self.task.get("outdoor")))
            if self.executor is not None:
                self.planning = self.executor.submit(self._mission_compute, *args)
                return self.command
            result = self._mission_compute(*args)
        else:
            if not self.planning.done():
                return self.command
            try:
                result = self.planning.result()
            except Exception as exc:
                self.planning = None
                self._ask("error", f"Mission decision failed: {exc}")
                return self.command
            self.planning = None
        self.mission_at = now
        if result is None:
            # A person or the other robot often blocks for a moment: hold (PX4 + CA stop at it) and
            # recheck for 3 s before asking to reverse (ugv-202, 2026-12-06).
            if self.blocked_since is None:
                self.blocked_since = now
            if now - self.blocked_since < 3.0:
                return self.command
            self.blocked_since = None
            if self.reverse_streak >= REVERSE_STREAK:
                self._ask("stuck", f"{REVERSE_STREAK} reverses without progress")
            else:
                self._start_reverse(now)
            return self.command
        self.blocked_since = None
        points, heading, mode, decision = result
        extend = self.mission is None or self._mission_needs_extension()
        # Keep the uploaded chain while it is drivable: each re-upload restarts PX4's mission, and on
        # real maps the straight/nudge choice flickers every decision (ugv-202, 2026-12-06).
        # A flickering ray or a missed point must persist before a re-upload (1.6 s at 0.25 m/s, 0.6 s at >=1.7 m/s);
        # a real block within 2.5*speed (1..2.5 m) is immediate.
        bad = not extend and (not self._mission_clear() or self._mission_missed())
        self.bad_since = (self.bad_since if self.bad_since is not None else now) if bad else None
        if extend or self.carrot_skip_straight or (bad and (now-self.bad_since >= min(1.6, max(0.6, 1.0/max(self.speed, 0.05))) or self._mission_blocked_near())):
            self.carrot_h, self.carrot_mode, self.carrot_wp = heading, mode, points[0]
            if mode == "side":
                self.carrot_base = heading  # a real turn into a side opening sets the new axis
            self.carrot_skip_straight = False
            self.mission_decision = decision
            self._set_mission(points, now)
        self.state = "driving"
        return self.command

    def decision_log(self):
        """One line per uploaded mission: why nav chose it (field debugging, ugv-202 corner 2026-12-18)."""
        if self.mission is None or self.pose is None:
            return None
        p = self.pose
        free = [free_length(self.grid, p, p.yaw + a, limit=8.0, unknown_ok=self._outdoor()) if self.grid is not None else float("nan")
                for a in (0.0, math.pi/2, -math.pi/2)]
        mode, fwd, lat = self.mission_decision or ("-", 0.0, 0.0)
        return (f"mission seq={self.mission_seq} mode={mode} goal_fwd={fwd} goal_lat={lat} "
                f"points={len(self.mission['waypoints'])} free_fwd={free[0]:.1f} free_left={free[1]:.1f} "
                f"free_right={free[2]:.1f} pose=({p.x:.2f},{p.y:.2f},{math.degrees(p.yaw):.0f}deg)")

    def _outdoor(self):
        return bool(self.task and self.task.get("outdoor"))

    def _mission_clear(self):
        """The ray to the next not-yet-reached waypoint is still known free."""
        for w in self.mission["waypoints"]:
            dx, dy = w["x"]-self.pose.x, w["y"]-self.pose.y
            d = math.hypot(dx, dy)
            if d > 0.6 and dx*math.cos(self.pose.yaw)+dy*math.sin(self.pose.yaw) > 0:
                return free_length(self.grid, self.pose, math.atan2(dy, dx), limit=d+0.3, unknown_ok=self._outdoor()) >= d+0.3-1e-6
        return False

    def _mission_blocked_near(self):
        """The ray to the next not-yet-reached waypoint is blocked within 2.5*speed (1..2.5 m)."""
        near = min(2.5, max(1.0, 2.5*self.speed))
        for w in self.mission["waypoints"]:
            dx, dy = w["x"]-self.pose.x, w["y"]-self.pose.y
            if math.hypot(dx, dy) > 0.6 and dx*math.cos(self.pose.yaw)+dy*math.sin(self.pose.yaw) > 0:
                return free_length(self.grid, self.pose, math.atan2(dy, dx), limit=near, unknown_ok=self._outdoor()) < near-1e-6
        return False

    def _mission_missed(self):
        """A waypoint already behind the robot (along the travel axis) that it never reached.

        After a CA swerve PX4 circles back to touch a missed waypoint and heads the wrong way
        (ugv-202, 2026-12-06); a fresh chain from here keeps it going forward instead.
        """
        c, s = math.cos(self.carrot_h), math.sin(self.carrot_h)
        here = self.pose.x*c + self.pose.y*s
        missed = False
        for i, w in enumerate(self.mission["waypoints"]):
            d = math.dist(self.pose.xy(), (w["x"], w["y"]))
            if d <= 0.6:
                self.mission_reached.add(i)  # touched points are done, not missed, once the robot drives past
            elif i not in self.mission_reached and w["x"]*c + w["y"]*s < here - 0.2:
                missed = True
        return missed

    def _mission_needs_extension(self):
        points = self.mission["waypoints"]
        target = points[-2] if len(points) > 1 else points[-1]
        # A short single point is already within 1.5 m when uploaded: wait until it is reached, else it re-uploads forever.
        near = 0.6 if len(points) == 1 and self.mission_short else 1.5
        return math.dist(self.pose.xy(), (target["x"], target["y"])) <= near

    def _set_mission(self, points, now):
        self.mission_at = now
        self.bad_since, self.mission_reached = None, set()
        self.mission_seq += 1
        self.mission = {"v": 1, "type": "mission", "task_id": self.task["task_id"], "seq": self.mission_seq,
                        "waypoints": [dict(zip(("x", "y"), p)) for p in points], "speed_mps": 0.25}
        self.goal = points[-1]
        self.mission_short = len(points) == 1 and math.dist(self.pose.xy(), points[0]) < 1.5
        self.last_mission_send = -math.inf
        if self.mission_progress is None:
            self.mission_progress = (now, self.pose.xy())

    def _recover(self, now):
        self._clear_junction()
        self._clear_path()
        limit = 5 if self.carrot else 3
        if self.recoveries >= limit:
            self._ask("stuck", f"{limit} consecutive recovery attempts exhausted")
            return
        if self.carrot and self.carrot_wp is not None:
            # Stuck going straight: the next carrot plan skips straight (side, else reverse).
            self.carrot_skip_straight = True
        self.recoveries += 1
        self.state = "recovering"
        self.reversing = now
        self.recovery_motion_at = None
        self.last_plan = -math.inf

    @staticmethod
    def _compute_path(planner, grid, pose, kind, task, home, visited, goal, parked, parked_offset=0.0,
                      allow_reverse=True, junction_bias=None, carrot=None):
        if grid.check(pose, 0.0, unknown=True) < 0:
            grid = grid.cleared_footprint(pose)  # robot pressed against a wall: own-body cells are map error
        if kind == "recovery":
            return (reverse_out(grid, pose, parked=parked, parked_offset=parked_offset) if allow_reverse else None), None, False
        base_planner = planner
        def preferred(grid, pose, goal, tolerance, parked, reverse_fallback=True, **kwargs):
            if parked and parked_offset:
                kwargs["parked_offset"] = parked_offset
            path = base_planner(grid, pose, goal, tolerance, parked, allow_reverse=False, **kwargs)
            if path is None and allow_reverse and reverse_fallback:
                path = base_planner(grid, pose, goal, tolerance, parked, allow_reverse=True, **kwargs)
            return path
        planner = preferred
        if kind == "explore" and carrot is not None:
            return Navigator._carrot_compute(planner, grid, pose, carrot, parked)
        if kind == "explore":
            if goal is not None:
                return planner(grid, pose, goal, 0.25, parked, max_expansions=500, reverse_fallback=False), goal, False
            sector = Pose(**task["sector"]) if "sector" in task else home
            candidates = select_frontiers(grid, pose, sector, visited, branch=junction_bias)
            if not candidates and junction_bias is not None:
                candidates = select_frontiers(grid, pose, sector, visited)
            if junction_bias is not None:
                origin, yaw = junction_bias
                xy = (origin[0]+1.9*math.cos(yaw), origin[1]+1.9*math.sin(yaw))
                # A short first entry may end before the 1.5 m commitment. Use
                # newly revealed floor to finish it before ranking frontiers.
                candidates.insert(0, Target(xy, [xy], "junction", 0.0))
            return_blocked = False
            for candidate in candidates:
                path = planner(grid, pose, candidate.xy, 0.25, parked, max_expansions=500,
                               reverse_fallback=candidate.kind == "frontier")
                if not path:
                    # Unreachable frontier cell: approach along its grid route; the map grows on the way.
                    for xy in reversed(candidate.route[:-1]):
                        if math.dist(xy, pose.xy()) < PARTIAL_MIN_M:
                            break
                        path = planner(grid, pose, xy, 0.25, parked, max_expansions=500,
                                       reverse_fallback=candidate.kind == "frontier")
                        if path:
                            break
                if path:
                    # Verify the return through known space before entering a far pocket.
                    end = path.poses[-1]
                    if home is not None and math.dist(end.xy(), home.xy()) > RETURN_CHECK_M:
                        if planner(grid, end, home.xy(), 0.4, False, unknown_tail=False) is None:
                            return_blocked = True
                            continue
                    return path, candidate.xy, False
            return None, None, not any(c.kind != "junction" for c in candidates) or return_blocked
        if kind == "return_home":
            if home is None:
                return None, None, False
            goal, tolerance = home.xy(), 0.4
        else:
            g = task["goal"]
            goal, tolerance = (g["x"], g["y"]), g["tol_m"]
        return planner(grid, pose, goal, tolerance, parked), goal, False

    def _choose_path(self, now):
        kind = "recovery" if self.reversing is not None else ("return_home" if self.link_return else self.task["kind"])
        if kind == "return_home" and self.home is None:
            self._ask("error", "No recorded home in this SLAM session")
            return
        if self.gap_job is not None and hasattr(self.gap_job, "done") and not self.gap_job.done():
            self.state, self.retry_at = "planning", now+0.1  # gaps pending: do not replan every wait tick
            return
        if self.planning is None:
            parked = self.parked_at is not None and self.parked_distance < 0.4
            args = (self.planner, self.grid, self.pose, kind, self.task.copy(), self.home,
                    list(self.visited), self.goal if self.path is not None else None, parked, self.parked_distance,
                    self.allow_reverse, self.junction_bias,
                    (self.carrot_h, self.carrot_wp, "skip" if self.carrot_skip_straight else self.carrot_mode)
                    if self.carrot and self.carrot_wp else None)
            if self.executor is not None:
                self.planning = self.executor.submit(self._compute_path, *args)
                return
            result = self._compute_path(*args)
        else:
            if not self.planning.done():
                return
            try:
                result = self.planning.result()
            except Exception as exc:
                self.planning = None
                self._ask("error", f"Planner failed: {exc}")
                return
            self.planning = None
        path, goal, empty = result
        if not empty:
            self.gap_job = None  # a real target exists again: gaps from before are stale
        if empty:
            # The map may still be filling in (just started, or moved to a new place): retry before asking.
            self.empty_count += 1
            if self.empty_count < DECIDE_RETRIES:
                self.state = "planning"
                self.retry_at = now + 1.0
            else:
                # Gaps are computed off the control loop (planning executor); wait for them before asking.
                if self.gap_job is None:
                    args = (self.grid, self.pose, self.home, self.task.copy(), list(self.visited))
                    if self.executor is None:
                        try:
                            self.gap_job = self._decide_payload(*args)
                        except Exception as exc:
                            logging.getLogger(__name__).warning("gap extraction failed: %s", exc)
                            self.gap_job = {}
                    else:
                        self.gap_job = self.executor.submit(self._decide_payload, *args)
                if hasattr(self.gap_job, "result"):
                    if not self.gap_job.done():
                        self.state, self.retry_at = "planning", now+0.1
                        return
                    try:
                        self.gap_job = self.gap_job.result()
                    except Exception as exc:
                        logging.getLogger(__name__).warning("gap extraction failed: %s", exc)
                        self.gap_job = {}
                extra, self.gap_job, self.empty_count = self.gap_job, None, 0
                self._ask("decide", "No safe unvisited sector target with a known return route", extra=extra)
        elif path is None:
            if kind == "recovery":
                self.reversing = None
                self.state = "planning"
                self.retry_at = now+0.5
                return
            if self.path is None:
                # A failed search is not a stuck robot: retry for ~3 s (0.5 s apart) before recovering.
                self.plan_failures += 1
                if self.plan_failures < PLAN_RETRIES:
                    self.state = "planning"
                    self.retry_at = now + 0.5
                else:
                    self.plan_failures = 0
                    self._recover(now)
        else:
            # An asynchronous plan may have been computed against an older
            # immutable grid. Verify it against the latest cells before joining.
            if not self._path_valid(path, 1):
                self.last_plan = -math.inf
                return
            self.plan_failures = self.empty_count = 0
            if getattr(path, "carrot", None) is not None:
                self.carrot_h, self.carrot_mode = path.carrot
                self.carrot_wp = goal
                self.carrot_skip_straight = False
            self.goal, self.path = goal, path
            self.follower.join(path, self.pose)
            self.state = "recovering" if kind == "recovery" else ("returning" if kind == "return_home" else "driving")

    def _path_valid(self, path, start_index):
        poses = path.poses[start_index:]
        if not poses:
            return True
        along = np.asarray(path.distances[start_index:])
        step = min(0.02, self.grid.res/2)
        guard = step/2 * (1 + math.hypot(HALF_LENGTH+0.35, HALF_WIDTH+0.35)/RADIUS)
        clearance = np.where(path.parked & (path.parked_offset+along <= 0.4+1e-9), path.leave, path.clearance)
        leaving = path.parked & (path.parked_offset+along <= 0.4+1e-9)
        reverse = path.reverse[start_index:]
        margins = self.grid.check_many([p.x for p in poses], [p.y for p in poses], [p.yaw for p in poses],
                                       clearance, ~reverse & ((path.unknown_tail & (path.length-along+step/2 <= 0.3+1e-9)) | leaving), guard)
        if np.any(reverse):
            rear = [p for p, r in zip(poses, reverse) if r]
            if np.any(self.grid.check_many([p.x for p in rear], [p.y for p in rear], [p.yaw for p in rear],
                                          0.0, False, guard) < 0):
                return False
        return bool(np.all(margins >= np.minimum(0.0, clearance)))

    def close(self):
        self._clear_junction()
        self._clear_path()
        if isinstance(self.executor, ThreadPoolExecutor):
            self.executor.shutdown(wait=False, cancel_futures=True)

    def _clear_junction(self, clear_decision=False):
        if self.junction_future is not None:
            self.junction_future.cancel()
        self.junction = self.junction_future = self.junction_bias = None
        if clear_decision:
            self.junction_decision = None
        self.last_junction_scan = -math.inf

    @staticmethod
    def _junction_choice(grid, pose, home, planner, allow_reverse):
        junction = detect_junction(grid, pose, require_junction=False)
        branch, reason = decide(junction)
        if branch is None and junction is not None:
            # Owner: a corridor wide enough for the car must be driven. Geometric choice (straight first,
            # else the widest side) and the normal planner finds the way in; strict entry checks were too tight.
            wide = [b for b in junction.branches if b.width >= 2*HALF_WIDTH+0.2 and b.free_length >= 1.0]
            wide.sort(key=lambda b: (b.kind != "straight", -b.width))
            for b in wide:
                reach = min(b.free_length, 1.5)
                yaw = pose.yaw + b.angle
                goal = (pose.x + reach*math.cos(yaw), pose.y + reach*math.sin(yaw))
                path = planner(grid, pose, goal, 0.35, True, allow_reverse=allow_reverse)
                if path is not None:
                    branch = replace(b, path=path)
                    reason = f"{b.kind} is wide enough ({b.width:.2f} m), planned in by the normal planner"
                    break
        if branch is not None and home is not None and math.dist(branch.path.poses[-1].xy(), home.xy()) > RETURN_CHECK_M:
            if planner(grid, branch.path.poses[-1], home.xy(), 0.4, False,
                       allow_reverse=allow_reverse, unknown_tail=False) is None:
                branch, reason = None, "entry has no verified known return route; normal frontier/recovery"
        return junction, branch, reason

    def _junction_tick(self, now):
        """Only future polling and state transitions run on the control loop."""
        if self.junction_bias is not None:
            origin, yaw = self.junction_bias
            if ((self.pose.x-origin[0])*math.cos(yaw)+(self.pose.y-origin[1])*math.sin(yaw)) > 1.5:
                self.junction_bias = None
            else:
                return False
        dwelling = self.junction is not None
        if dwelling and now-self.junction_at < self.junction_dwell_s-1e-9:
            return True
        if self.junction_future is None:
            if not dwelling and now-self.last_junction_scan < 0.4:
                return False
            self.last_junction_scan = now
            self.junction_scan_pose = self.pose
            fn, args = ((self._junction_choice, (self.grid, self.pose, self.home, self.planner, self.allow_reverse))
                        if dwelling else (detect_junction, (self.grid, self.pose)))
            if self.executor is not None:
                self.junction_future = self.executor.submit(fn, *args)
                return dwelling
            result = fn(*args)
        else:
            if not self.junction_future.done():
                return dwelling
            try:
                result = self.junction_future.result()
            except Exception as exc:
                self.junction_future = None
                self._ask("error", f"Junction analysis failed: {exc}")
                return True
            self.junction_future = None
        if dwelling:
            refreshed, branch, reason = result
            if branch is not None and not self._path_valid(branch.path, 1):
                branch, reason = None, "entry changed during analysis; normal frontier/recovery"
            report = refreshed or self.junction
            scores = ", ".join(f"{b.kind}(a={math.degrees(b.angle):.0f},free={b.free_length:.1f},"
                               f"w={b.width:.2f},unknown={b.unknown_mass:.2f},"
                               f"feasible={b.feasible},score={b.score:.2f})" for b in report.branches)
            self.junction_decision = f"junction {self.junction.kind}: {scores}; decision={branch.kind if branch else 'frontier'}: {reason}"
            logging.getLogger(__name__).info(self.junction_decision)
            self.handled_junctions.append(self.junction.pose.xy())
            self.junction = None
            self.state, self.goal, self.last_plan = "planning", None, -math.inf
            if branch is not None:
                self.junction_bias = (report.pose.xy(), report.pose.yaw+branch.angle)
                self.path, self.goal = branch.path, branch.path.poses[-1].xy()
                self.follower.join(self.path, self.pose)
                self.state, self.last_plan = "driving", now
            return False
        # The worker result must still describe this neighbourhood/heading.
        if (result is not None and math.dist(self.pose.xy(), self.junction_scan_pose.xy()) <= 0.2 and
                abs(math.atan2(math.sin(self.pose.yaw-self.junction_scan_pose.yaw),
                               math.cos(self.pose.yaw-self.junction_scan_pose.yaw))) <= 0.2 and
                math.dist(self.pose.xy(), result.pose.xy()) <= LOOKAHEAD+0.05 and
                all(math.dist(result.pose.xy(), xy) > 1.0 for xy in self.handled_junctions)):
            self._clear_path()
            self.goal = None
            self.junction, self.junction_at = result, now
            self.state = "junction"
            self.junction_decision = f"junction {result.kind}: dwelling {self.junction_dwell_s:g} s for refreshed map"
            return True
        return False

    def tick(self, now, unix_ms):
        self.neutral()
        if self.task is None:
            return self.command
        lost = now-max(self.heartbeat_at, self.task_at) > self.link_loss_s
        # Pose must be fresh (0.5 s); the map only refreshes ~1 Hz and a large map takes a slower NUC
        # a few hundred ms to ingest, so it may be up to MAP_STALE_S old.
        fresh = (self.pose is not None and self.grid is not None and
                 now-self.pose_at < 0.5 and now-self.map_at < MAP_STALE_S)
        if self.request and self.request["kind"] == "error":
            if not (self.stale_error and fresh):
                return self.command  # Session/sensor faults require a new task after repair.
            # A sensor-stream gap healed by itself: resume the same task.
            self.stale_error, self.request, self.state = False, None, "planning"
            self.last_plan = -math.inf
        if self.home_wait_until is not None:
            if self.home is None and now < self.home_wait_until:
                return self.command
            self.home_wait_until = None
            if self.home is None:
                self._ask("error", "SLAM session changed; home and map discarded")
                return self.command
        if lost and not self.link_return:
            if self.home is None:
                self._ask("error", "Cannot return on link loss: no recorded home")
                return self.command
            self.link_return = True
            self._clear_junction()
            self._clear_path()
            self.goal, self.state, self.last_plan = self.home.xy(), "returning", -math.inf
            self._ask("link_lost_returning", "GCS heartbeat missing; task abandoned, returning home", hold=False)
        if self.state in ("idle", "holding", "waiting"):
            if (self.task["kind"] == "hold" and not self.link_return and
                    (unix_ms >= self.task["expires_unix_ms"] or
                     ("max_time_s" in self.task and now-self.task_at >= self.task["max_time_s"]))):
                self._ask("decide", "Hold task expired; holding")
            return self.command
        if not fresh:
            # Brief SLAM/map gaps (e.g. right at Start) hold still; only a lasting gap becomes an error.
            if self.stale_since is None:
                self.stale_since = now
                if self.explore_mode != "mission":
                    # Mission mode: PX4 keeps its uploaded waypoints and CA guards from raw LiDAR, so a
                    # brief gap must not hold PX4 (edge holds on "stalled"); only a lasting gap errors.
                    self._clear_junction()
                    self._clear_path()
                    self.state = "stalled"  # not a waiting state: keeps checking, lease off
            if now - self.stale_since >= STALE_GRACE_S:
                self._ask("error", "Pose or mapper stream older than 0.5 s (or full map missing)")
                self.stale_error = True
            return self.command
        if self.stale_since is not None and self.state == "stalled" and self.request is None:
            self.state, self.last_plan = "planning", -math.inf
        self.stale_since = None
        if self.home is None:
            self._ask("error", "Home was reset; send a new task to record a new home")
            return self.command
        if not self.link_return:
            expired = unix_ms >= self.task["expires_unix_ms"]
            timed_out = "max_time_s" in self.task and now-self.task_at >= self.task["max_time_s"]
            if expired or timed_out:
                self._ask("decide", "Task expired or maximum duration reached; holding")
                return self.command
        kind = "return_home" if self.link_return else self.task["kind"]
        if self.explore_mode == "mission":
            return self._mission_tick(now, kind)
        if kind == "explore" and self.carrot and self.carrot_wp is not None:
            d = math.dist(self.pose.xy(), self.carrot_wp)
            if self.carrot_mode == "straight" and d <= CARROT_LOOKAHEAD:
                # Next waypoint 2 m beyond the current one, same heading: replan without stopping.
                self.carrot_wp = (self.carrot_wp[0] + CARROT_STEP*math.cos(self.carrot_h),
                                  self.carrot_wp[1] + CARROT_STEP*math.sin(self.carrot_h))
                self.last_plan = -math.inf
                self.recoveries = 0  # progress made: only consecutive failures count as stuck
            elif self.carrot_mode != "straight" and d <= 0.45:
                after_reverse = self.carrot_mode == "reverse"
                self._carrot_reset(self.carrot_h)  # after a side turn or reverse: straight again
                self.recoveries = 0
                # Straight was just blocked here: after backing up, look at the sides first.
                self.carrot_skip_straight = after_reverse
                self._clear_path()
                self.last_plan = -math.inf
            self.goal = self.carrot_wp
        elif kind == "explore":
            if self.reversing is None and self._junction_tick(now):
                return self.command
            if not self.visited or math.dist(self.pose.xy(), self.visited[-1]) >= 0.2:
                self.visited.append(self.pose.xy())
            arrived = self.goal is not None and math.dist(self.pose.xy(), self.goal) <= 0.25
            if arrived:
                self._clear_path()
                self.goal = None
                self.last_plan = -math.inf
        elif kind in ("goto", "return_home"):
            goal = self.home.xy() if kind == "return_home" else (self.task["goal"]["x"], self.task["goal"]["y"])
            reason = self._arrival(now, kind, goal, False)
            if reason:
                self._clear_path()
                self.state = "holding"
                if not self.link_return:
                    self._ask("done", reason, hold=False)
                return self.command
        if self.reversing is not None and self.path is not None:
            finished = self.follower.index >= len(self.path.poses)-2
            timed_out = (self.recovery_motion_at is not None and
                         now-self.recovery_motion_at+0.05 > self.path.length/0.15+1e-9)
            if finished or timed_out:
                self._clear_path()
                self.last_plan = -math.inf
                # Recovery travel counts toward the original parked-leave allowance.
                self.state = "planning"
        if self.map_dirty and self.path is not None:
            self.map_dirty = False
            if not self._path_valid(self.path, max(1, self.follower.index)):
                self._recover(now)
                return self.command
        # Replan from the *current* continuous pose; joining never inserts a stop.
        # Keep the current target during a replan to avoid switching frontiers at 1 Hz.
        if self.path is None and self.planning is None and now < self.retry_at:
            return self.command  # waiting before the next search after a failed one
        manoeuvre = self.path is not None and bool(np.any(self.path.reverse))
        if self.planning is not None or (not manoeuvre and now-self.last_plan >= 1.0) or self.path is None:
            self.last_plan = now
            self._choose_path(now)
            if self.path is None:
                return self.command
        desired = self.follower.command(self.pose, self.task["speed_mps"] if not self.link_return else 0.25, now)
        remaining = self.path.length-self.path.distances[self.follower.index]
        if not self.follower.safe_command(self.grid, self.pose, desired, remaining):
            self._recover(now)
            return self.command
        if self.reversing is not None and desired.speed < 0 and self.recovery_motion_at is None:
            self.recovery_motion_at = now
        if desired.valid:
            self.history.append((now, self.pose.xy()))
            while len(self.history) > 1 and self.history[1][0] <= now-6:
                self.history.popleft()
            if (self.history and now-self.history[0][0] >= 6 and
                    max(math.dist(p, self.history[0][1]) for _, p in self.history) < 0.05):
                self._recover(now)
                return self.command
        else:
            self.history.clear()
        self.command = desired
        return desired

    def messages(self, now, unix_ms):
        result = []
        if self.mission and now-self.last_mission_send >= 1.0:
            self.last_mission_send = now
            result.append(self.mission)  # same seq retries UDP loss / Start arming; edge deduplicates
        if self.pose is not None and now-self.last_progress >= 1:
            self.last_progress = now
            path = self.path.poses[self.follower.index:] if self.path else []
            if len(path) > 50:
                path = [path[round(i*(len(path)-1)/49)] for i in range(50)]
            distance = max(0, self.path.length-self.path.distances[self.follower.index]) if self.path else 0.0
            if self.mission:
                points = [(p["x"], p["y"]) for p in self.mission["waypoints"]]
                distance = sum(math.dist(a, b) for a, b in zip([self.pose.xy()]+points, points))
            message = {"v": 1, "type": "progress", "task_id": self.task["task_id"] if self.task else "idle",
                       "state": self.state, "pose": asdict(self.pose), "path": [[p["x"], p["y"]] for p in self.mission["waypoints"]] if self.mission else [list(p.xy()) for p in path],
                       "dist_left_m": distance,
                       "recoveries": self.recoveries, "slam_session": self.session, "version": VERSION, "unix_ms": unix_ms}
            if self.home:
                message["home"] = asdict(self.home)
            if self.goal:
                message["goal"] = dict(zip(("x", "y"), self.goal))
            if self.junction_decision:
                message["junction_decision"] = self.junction_decision
            result.append(message)
        if self.reverse and now-self.reverse["sent"] >= 1.0:
            self.reverse["sent"] = now  # same seq until the edge answers; it deduplicates
            result.append({"v": 1, "type": "reverse", "task_id": self.task["task_id"], "seq": self.reverse["seq"],
                           "distance_m": round(self.reverse["distance"], 2), "steer": self.reverse["steer"]})
        if self.request and now-self.last_request >= 2:
            self.last_request = now
            result.append(self.request)
        return result
