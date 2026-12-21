"""20 Hz pure pursuit. Commands are heading in the SLAM frame and signed speed."""
from dataclasses import dataclass
import math
import time

import numpy as np

from .grid import RADIUS, advance, wrap


@dataclass(frozen=True)
class Command:
    heading: float = 0.0
    speed: float = 0.0

    @property
    def valid(self):
        return self.speed != 0.0


class Follower:
    LOOKAHEAD = 0.35  # heading-encoding scale (heading = yaw + curvature*LOOKAHEAD); keep fixed
    PURSUIT_LOOKAHEAD = 0.8  # target distance for curvature: 0.35 m made the car sway
    CURVATURE_RATE = 1.5  # 1/m per s: limit how fast the steering request can change
    CUSP_DWELL = 0.6

    def __init__(self):
        self.path, self.index = None, 0
        self.runs, self.run = [], 0
        self.last_direction, self.switch_at = 0, None

    def join(self, path, pose=None):
        self.path, self.index, self.run = path, 0, 0
        self.runs = []
        if path is None:
            return
        length = 0.0
        distances = np.asarray(path.distances)
        for segment in path.segments:
            length += segment.length
            end = int(np.argmin(abs(distances-length)))
            if self.runs and self.runs[-1][1] == segment.direction:
                self.runs[-1] = (end, segment.direction)
            else:
                self.runs.append((end, segment.direction))
        if pose is not None and self.runs:
            # Never join across a cusp just because its later leg is nearby.
            self.index = min(range(self.runs[0][0]+1), key=lambda i:
                             math.dist(pose.xy(), path.poses[i].xy()) +
                             0.2*abs(wrap(pose.yaw-path.poses[i].yaw)))

    def gate_direction(self, command, now):
        """Retain direction history across replans and recovery path replacement."""
        if not command.valid:
            return command
        direction = 1 if command.speed > 0 else -1
        if self.last_direction and direction != self.last_direction:
            if self.switch_at is None:
                self.switch_at = now
            if now-self.switch_at < self.CUSP_DWELL-1e-9:
                return Command(command.heading, 0.0)
        self.last_direction, self.switch_at = direction, None
        return command

    _last_curvature = None
    _last_at = None

    def command(self, pose, speed=0.25, now=None):
        now = time.monotonic() if now is None else now
        path = self.path
        if path is None or not self.runs:
            return Command(pose.yaw, 0.0)
        end, direction = self.runs[self.run]
        stop = min(end+1, self.index+40)
        self.index = min(range(self.index, stop), key=lambda i: math.dist(pose.xy(), path.poses[i].xy()))
        distance = math.dist(pose.xy(), path.poses[end].xy())
        if self.index >= end-1 and distance <= 0.015:
            if self.run+1 == len(self.runs):
                return Command(pose.yaw, 0.0)
            if self.switch_at is None:
                self.switch_at = now
            if now-self.switch_at < self.CUSP_DWELL-1e-9:
                return Command(pose.yaw, 0.0)
            self.run += 1
            self.index = end
            end, direction = self.runs[self.run]
        target = self.index
        while target < end and path.distances[target]-path.distances[self.index] < self.PURSUIT_LOOKAHEAD:
            target += 1
        q = path.poses[target]
        dx, dy = q.x-pose.x, q.y-pose.y
        lateral = -dx*math.sin(pose.yaw)+dy*math.cos(pose.yaw)
        curvature = max(-1/RADIUS, min(1/RADIUS, 2*lateral/max(1e-6, dx*dx+dy*dy)))
        last = getattr(self, "_last_curvature", None)
        if last is not None and self._last_at is not None and now > self._last_at:
            step = self.CURVATURE_RATE*(now-self._last_at)
            curvature = max(last-step, min(last+step, curvature))
        self._last_curvature, self._last_at = curvature, now
        # Reverse lookahead is behind the axle; heading is still BODY yaw.
        heading = wrap(pose.yaw+direction*curvature*self.LOOKAHEAD)
        limit = min(0.25, max(0.0, speed)) if direction > 0 else (0.15 if speed > 0 else 0.0)
        remaining = path.distances[end]-path.distances[self.index]
        magnitude = min(limit, max(distance, remaining)/0.05)
        return self.gate_direction(Command(heading, direction*magnitude), now)

    @staticmethod
    def safe_command(grid, pose, command, remaining=math.inf):
        if not command.valid:
            return True
        direction = 1 if command.speed > 0 else -1
        curvature = direction*wrap(command.heading-pose.yaw)/Follower.LOOKAHEAD
        # Check actual pursuit, including deviations from the lattice path,
        # over the next braking/control horizon. Never drive into mapped cells.
        # Reverse requires the complete body and control horizon to be known free.
        now_margin = grid.check(pose, 0.0, unknown=direction > 0)
        if now_margin < 0:
            return False
        for d in (abs(command.speed)*0.05, abs(command.speed)*0.2):
            margin = grid.check(advance(pose, curvature, math.copysign(d, command.speed)),
                                0.0, unknown=direction > 0)
            # Keep a 0.015 m guard, except when already closer than that and moving away (parked by a chair leg).
            if margin < 0 or (margin < 0.015 and margin < now_margin - 1e-4):
                return False
        return True
