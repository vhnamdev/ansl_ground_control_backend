#!/usr/bin/env python3
"""UDP <-> Gazebo bridge for the Go fleet simulator (orgcs-edge sim).

Go -> bridge (UDP JSON, ~20 Hz per robot): {"robot_id", "vx", "vy", "vz", "wz"}
    body-frame velocities (m/s, rad/s), exactly what the Go sim computed.
bridge -> Go (sent to the sender's address, 20 Hz): {"robot_id", "e", "n", "u", "yaw"}
    pose in the robot's own home frame (ENU metres from its spawn point, yaw ENU rad).

A command older than 0.5 s is replaced by zero velocity (safety).
Gazebo topics are reached through ros_gz_bridge's parameter_bridge, started here.

Needs: source /opt/ros/humble/setup.bash
"""
import argparse
import json
import math
import os
import signal
import socket
import subprocess
import sys
import time

import rclpy
from geometry_msgs.msg import Twist
from nav_msgs.msg import Odometry
from rclpy.signals import SignalHandlerOptions
from std_msgs.msg import Bool

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from gen_world import UAV_REST_Z, model_name, robot_pose  # noqa: E402

STALE_S = 0.5
MAX_V = 10.0  # m/s or rad/s; anything bigger is a bad packet


class Robot:
    def __init__(self, node, r):
        self.id, self.kind = r["robot_id"], r["vehicle_type"]
        self.name = model_name(self.id)
        self.x0, self.y0, _ = robot_pose(r)
        self.cmd, self.cmd_t, self.addr, self.pose = (0.0, 0.0, 0.0, 0.0), 0.0, None, None
        if self.kind == "uav":
            self.cmd_topic = f"/{self.name}/gazebo/command/twist"
            self.enable = node.create_publisher(Bool, f"/{self.name}/enable", 1)
        else:
            self.cmd_topic = f"/model/{self.name}/cmd_vel"
            self.enable = None
        self.odom_topic = f"/model/{self.name}/odometry"
        self.pub = node.create_publisher(Twist, self.cmd_topic, 1)
        node.create_subscription(Odometry, self.odom_topic, self.on_odom, 10)

    def bridge_args(self):
        a = [f"{self.odom_topic}@nav_msgs/msg/Odometry[ignition.msgs.Odometry",
             f"{self.cmd_topic}@geometry_msgs/msg/Twist]ignition.msgs.Twist"]
        if self.enable:
            a.append(f"/{self.name}/enable@std_msgs/msg/Bool]ignition.msgs.Boolean")
        return a

    def on_odom(self, m):
        p, q = m.pose.pose.position, m.pose.pose.orientation
        yaw = math.atan2(2 * (q.w * q.z + q.x * q.y), 1 - 2 * (q.y * q.y + q.z * q.z))
        u = max(0.0, p.z - UAV_REST_Z) if self.kind == "uav" else 0.0
        self.pose = {"robot_id": self.id, "e": p.x - self.x0, "n": p.y - self.y0, "u": u, "yaw": yaw}

    def tick(self, now, sock):
        vx, vy, vz, wz = self.cmd if now - self.cmd_t <= STALE_S else (0.0, 0.0, 0.0, 0.0)
        t = Twist()
        t.linear.x, t.angular.z = vx, wz
        if self.kind == "uav":
            t.linear.y, t.linear.z = vy, vz
            self.enable.publish(Bool(data=True))
        self.pub.publish(t)
        if self.addr and self.pose:
            sock.sendto(json.dumps(self.pose).encode(), self.addr)


def parse(data):
    """Validate one command packet (trust boundary); None if malformed."""
    try:
        m = json.loads(data)
        v = tuple(float(m.get(k, 0.0)) for k in ("vx", "vy", "vz", "wz"))
        if not isinstance(m["robot_id"], str) or not all(math.isfinite(x) and abs(x) <= MAX_V for x in v):
            return None
        return m["robot_id"], v
    except (ValueError, KeyError, TypeError, AttributeError):
        return None


def main():
    root = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    ap = argparse.ArgumentParser()
    ap.add_argument("--fleet", default=os.path.join(root, "deploy/seed/sim-fleet.json"))
    ap.add_argument("--listen", default="0.0.0.0:47900", help="UDP address the Go sim sends to")
    ap.add_argument("--rate", type=float, default=20.0)
    a = ap.parse_args()
    with open(a.fleet) as f:
        fleet = json.load(f)

    # Own the signals so the ROS context is still valid for the final zero command.
    rclpy.init(signal_handler_options=SignalHandlerOptions.NO)
    # Background jobs start with SIGINT ignored: restore it so run.sh can stop us.
    for sig in (signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, signal.default_int_handler)
    node = rclpy.create_node("orgcs_gazebo_bridge")
    robots = {r["robot_id"]: Robot(node, r) for r in fleet["robots"] if r.get("gazebo")}
    gzb = subprocess.Popen(["ros2", "run", "ros_gz_bridge", "parameter_bridge"] +
                           [x for r in robots.values() for x in r.bridge_args()], start_new_session=True)
    host, port = a.listen.rsplit(":", 1)
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind((host, int(port)))
    sock.setblocking(False)
    log = node.get_logger()
    log.info(f"listening on udp {a.listen} for {sorted(robots)}")

    def tick():
        now = time.monotonic()
        while True:
            try:
                data, addr = sock.recvfrom(2048)
            except BlockingIOError:
                break
            m = parse(data)
            r = robots.get(m[0]) if m else None
            if r is None:
                continue
            if r.addr != addr:
                log.info(f"{r.id}: Go sim at {addr}")
            r.cmd, r.cmd_t, r.addr = m[1], now, addr
        for r in robots.values():
            r.tick(now, sock)

    node.create_timer(1.0 / a.rate, tick)
    try:
        rclpy.spin(node)
    except KeyboardInterrupt:
        pass
    finally:
        for r in robots.values():  # DiffDrive keeps the last command: stop before leaving
            r.pub.publish(Twist())
        time.sleep(0.2)
        os.killpg(gzb.pid, signal.SIGINT)  # `ros2 run` and the parameter_bridge it forks
        gzb.wait(5)


if __name__ == "__main__":
    main()
