#!/usr/bin/env python3
"""ROS 2 node: FAST-LIO /cloud_registered + /Odometry -> OLM2 UDP datagrams (see README)."""
import math
import os
import socket
import sys
import time

import numpy as np
import rclpy
from nav_msgs.msg import Odometry
from rclpy.node import Node
from rclpy.qos import qos_profile_sensor_data
from sensor_msgs.msg import PointCloud2

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from local_map_core import (Grid, encode_datagram, encode_odom, extrapolate_pose, pos_var_from_cov,  # noqa: E402
                            handle_reset_datagram, pose_datagram)

_NP = {1: "i1", 2: "u1", 3: "i2", 4: "u2", 5: "i4", 6: "u4", 7: "f4", 8: "f8"}


def cloud_xyz(msg):
    f = {x.name: x for x in msg.fields}
    dt = np.dtype({"names": ["x", "y", "z"], "formats": [_NP[f[k].datatype] for k in "xyz"],
                   "offsets": [f[k].offset for k in "xyz"], "itemsize": msg.point_step})
    a = np.frombuffer(bytes(msg.data), dt, count=msg.width * msg.height)
    return np.stack([a["x"], a["y"], a["z"]], axis=1).astype(np.float32)


class LocalMap(Node):
    def __init__(self):
        super().__init__("orgcs_local_map")
        p = self.declare_parameter
        host, port = p("udp_host", "127.0.0.1").value, p("udp_port", 47802).value
        self.addr = (host, int(port))
        nav_port = int(p("nav_udp_port", 0).value)
        self.nav_addr = ("127.0.0.1", nav_port) if nav_port > 0 else None
        self.grid = Grid(p("resolution_m", 0.10).value, p("extent_m", 200.0).value,
                         p("band_min_m", -0.35).value, p("band_max_m", 1.2).value,
                         p("min_range_m", 0.3).value, p("max_range_m", 25.0).value,
                         int(p("max_points", 3000).value))
        self.ev_addr = (host, int(p("ev_udp_port", 47803).value)) if p("ev_enabled", True).value else None
        # SLAM health: FAST-LIO keeps publishing IMU-only odometry when the LiDAR link drops and
        # drifts hundreds of metres (2026-12-01). Unhealthy = no recent cloud or impossible speed:
        # EV quality 0 (the edge then sends nothing to PX4), the grid freezes, and the heartbeat
        # file goes stale so run.sh restarts FAST-LIO.
        self.max_speed = p("max_speed_mps", 3.0).value
        self.cloud_timeout = p("cloud_timeout_s", 1.0).value
        self.heartbeat = p("heartbeat_file", "/tmp/orgcs-slam-ok").value
        self.last_cloud, self.diverged, self.prev = 0.0, False, None
        rc_file = p("reset_counter_file", "/tmp/orgcs-slam-reset").value
        try:  # each FAST-LIO restart is a new SLAM session for EKF2
            self.reset_counter = (int(open(rc_file).read() or 0) + 1) & 0xFF
        except (OSError, ValueError):
            self.reset_counter = 0
        try:
            open(rc_file, "w").write(str(self.reset_counter))
        except OSError:
            pass
        self.scan_period = 1.0 / p("scan_rate_hz", 5.0).value
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.seq, self.sent_version, self.last_scan = 0, -1, 0.0
        self.pose, self.last_stamp = None, None  # pose = (x, y, z, yaw)
        self.create_subscription(Odometry, p("odom_topic", "/Odometry").value,
                                 self.on_odom, qos_profile_sensor_data)
        # Reliable, depth 1: FAST-LIO publishes ~600 KB reliable clouds; best-effort loses every fragmented one.
        self.create_subscription(PointCloud2, p("cloud_topic", "/cloud_registered").value,
                                 self.on_cloud, 1)
        self.create_timer(1.0 / p("pose_rate_hz", 5.0).value, self.send_pose)
        self.create_timer(1.0 / p("map_rate_hz", 1.0).value, self.send_map)
        self.create_timer(0.5, self.beat)
        self.reset_sock = None
        reset_port = int(p("reset_udp_port", 47804).value)
        if reset_port > 0:
            self.reset_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            self.reset_sock.bind(("127.0.0.1", reset_port))
            self.reset_sock.setblocking(False)
            self.create_timer(0.2, self.poll_reset)
        # EV to PX4 at a steady rate (EKF2 drops vision with gaps > 200 ms); see extrapolate_pose.
        self.ev_prev = self.ev_last = None   # (odom stamp s, (x, y, z)) of the last two SLAM poses
        self.ev_q, self.ev_var, self.ev_arrival = None, float("nan"), 0.0
        if self.ev_addr:
            self.create_timer(1.0 / p("ev_rate_hz", 25.0).value, self.send_ev)

    def poll_reset(self):
        while True:
            try:
                data, _ = self.reset_sock.recvfrom(65535)
            except BlockingIOError:
                return
            if handle_reset_datagram(self.grid, data):
                self.get_logger().info("local map cleared (SLAM session unchanged)")
                self.send_map()  # Bypass the timer without restarting map_seq or the SLAM session.

    def healthy(self):
        return not self.diverged and time.monotonic() - self.last_cloud < self.cloud_timeout

    def beat(self):
        if self.healthy():
            try:
                with open(self.heartbeat, "w") as f:
                    f.write(str(time.time()))
            except OSError:
                pass
        elif self.diverged:
            self.get_logger().error("SLAM diverged (speed > %.1f m/s): EV quality 0, waiting for restart" % self.max_speed,
                                    throttle_duration_sec=5.0)

    def on_odom(self, m):
        stamp = m.header.stamp.sec + m.header.stamp.nanosec * 1e-9
        if self.last_stamp is not None and stamp < self.last_stamp - 1.0:
            self.get_logger().warn("odometry time went backwards: new SLAM session, resetting map")
            self.grid.reset()
            self.seq, self.sent_version = 0, -1
            self.reset_counter = (self.reset_counter + 1) & 0xFF
        self.last_stamp = stamp
        q, pos = m.pose.pose.orientation, m.pose.pose.position
        if self.prev is not None and stamp > self.prev[0]:
            dt = stamp - self.prev[0]
            if dt > 0.02 and math.dist((pos.x, pos.y), self.prev[1]) / dt > self.max_speed:
                self.diverged = True  # latched until FAST-LIO restarts (new process)
        if self.prev is None or stamp - self.prev[0] > 0.02:
            self.prev = (stamp, (pos.x, pos.y))
        yaw = math.atan2(2 * (q.w * q.z + q.x * q.y), 1 - 2 * (q.y * q.y + q.z * q.z))
        self.pose = (pos.x, pos.y, pos.z, yaw)
        if self.ev_addr:
            self.ev_prev, self.ev_last = self.ev_last, (stamp, (pos.x, pos.y, pos.z))
            self.ev_q, self.ev_var = (q.w, q.x, q.y, q.z), pos_var_from_cov(m.pose.covariance)
            self.ev_arrival = time.monotonic()

    def send_ev(self):
        p = extrapolate_pose(self.ev_prev, self.ev_last, time.monotonic() - self.ev_arrival)
        if p is None or self.ev_q is None:
            return
        try:  # stamped now (the edge's clock); EKF2_EV_DELAY covers the SLAM latency
            self.sock.sendto(encode_odom(int(time.time() * 1e6), self.reset_counter, p, self.ev_q, (0.0, 0.0, 0.0),
                                         self.ev_var, 100.0 if self.healthy() else 0.0), self.ev_addr)
        except OSError as e:
            self.get_logger().warn("ev udp send failed: %s" % e, throttle_duration_sec=10.0)

    def on_cloud(self, m):
        now = time.monotonic()
        if m.width * m.height >= 50:
            self.last_cloud = now
        if self.pose is None or not self.healthy() or now - self.last_scan < self.scan_period:
            return  # rate limit: older scans are dropped
        self.last_scan = now
        self.grid.integrate(cloud_xyz(m), self.pose)

    def _send(self, b):
        for addr in (self.addr, self.nav_addr):
            if addr is None:
                continue
            try:
                self.sock.sendto(b, addr)
            except OSError as e:
                self.get_logger().warn("udp send failed: %s" % e, throttle_duration_sec=10.0)

    def send_pose(self):
        if self.pose is None:
            return
        g = self.grid
        self._send(pose_datagram(self.seq, g.res, g.ox, g.oy,
                                 (self.pose[0], self.pose[1], self.pose[3])))

    def send_map(self):
        if self.pose is None or self.grid.version == self.sent_version:
            return
        v = self.grid.version
        b = encode_datagram(self.grid, self.seq + 1, (self.pose[0], self.pose[1], self.pose[3]))
        self.sent_version = v
        self.seq += 1
        self._send(b)


def main():
    rclpy.init()
    try:
        rclpy.spin(LocalMap())
    except (KeyboardInterrupt, rclpy.executors.ExternalShutdownException):
        pass
    except Exception:
        if rclpy.ok():  # SIGTERM invalidates the context mid-spin; that is a normal stop
            raise


if __name__ == "__main__":
    main()
