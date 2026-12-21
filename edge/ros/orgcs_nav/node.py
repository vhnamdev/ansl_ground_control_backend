#!/usr/bin/env python3
"""Thin ROS Humble/UDP adapter. The core and simulator do not import ROS."""
import argparse
from collections import deque
from concurrent.futures import ThreadPoolExecutor
import ipaddress
import math
import os
import socket
import threading
import time

import rclpy
from nav_msgs.msg import Odometry
from rclpy.node import Node
from rclpy.qos import qos_profile_sensor_data
from std_msgs.msg import Bool, Float32MultiArray

from core.contract import decode, encode
from core.grid import HEADER, Pose, decode_olm2
from core.navigation import Navigator


def address(value):
    host, port = value.rsplit(":", 1)
    ip = ipaddress.ip_address(host)
    if ip.version != 4 or not ip.is_loopback or not 0 < int(port) < 65536:
        raise ValueError("navigation UDP endpoints must be numeric loopback IPv4 addresses")
    return host, int(port)


def gate_reason(output, generation, pose, mapper, now):
    """Why a computed command may not be published as fresh (None = publishable)."""
    if output is None:
        return "no_output"
    if output[2] != generation:
        return "generation"
    if now - output[1] > 0.35:  # slower NUC + large maps: CA (0.3 s) and firmware (0.5 s) still gate
        return f"output_age={now - output[1]:.2f}"
    if pose is None or now - pose[1] >= 0.5:
        return "pose_stale"
    if mapper is None or now - mapper >= 1.5:  # map refreshes ~1 Hz; pose stays < 0.5 s
        return "map_stale"
    return None


DRIVING_STATES = frozenset({"planning", "driving", "recovering", "returning"})


def drive_enabled(dry_run, running, state, explore_mode="guided"):
    """The guided lease is local to the robot, so a GCS link loss can still drive it home."""
    return bool(explore_mode != "mission" and not dry_run and running and state in DRIVING_STATES)


class NavNode(Node):
    def __init__(self, force_dry_run=False):
        super().__init__("orgcs_nav")
        self.dry_run = self.declare_parameter("dry_run", True).value or force_dry_run
        link_loss = float(self.declare_parameter("link_loss_s", 15.0).value)
        self.planner_pool = ThreadPoolExecutor(max_workers=1, thread_name_prefix="nav-plan")
        self.nav = Navigator(link_loss, executor=self.planner_pool,
                             allow_reverse=bool(self.declare_parameter("allow_reverse", True).value),
                             junction_dwell_s=float(self.declare_parameter("junction_dwell_s", 4.0).value),
                             explore_mode=self.declare_parameter("explore_mode", "mission").value)
        self.last_junction_decision = None
        self.last_mission_seq, self.last_state = 0, None
        self.destination = address(os.getenv("ORGCS_EDGE_NAV_LISTEN_UDP", "127.0.0.1:47807"))
        self.edge_sock = self.bind(address(os.getenv("ORGCS_EDGE_NAV_UDP", "127.0.0.1:47806")))
        self.map_sock = self.bind(("127.0.0.1", int(self.declare_parameter("grid_udp_port", 47805).value)))
        self.tx = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.pub = self.create_publisher(Float32MultiArray, "/orgcs_nav/cmd", 1)
        # Continuous drive lease for the CA guided mode: true only while a task is being driven (never in dry-run).
        self.enable_pub = self.create_publisher(Bool, "/orgcs_nav/enable", 1)
        self.lock, self.pending = threading.Lock(), deque(maxlen=256)
        self.pose_input, self.map_input, self.output = None, None, None
        self.generation, self.running = 0, True
        self.last_stamp, self.last_seq = None, None
        self.session_file = self.declare_parameter("slam_session_file", "/tmp/orgcs-slam-reset").value
        self.session_token = None
        self.create_subscription(Odometry, self.declare_parameter("odom_topic", "/Odometry").value,
                                 self.on_pose, qos_profile_sensor_data)
        self.worker = threading.Thread(target=self.work, daemon=True)
        self.worker.start()
        self.create_timer(0.05, self.control)
        self.get_logger().info(f"orgcs-nav started dry_run={self.dry_run}; ROS_DOMAIN_ID={os.getenv('ROS_DOMAIN_ID', '0')}")

    @staticmethod
    def bind(addr):
        sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        sock.bind(addr)
        sock.setblocking(False)
        return sock

    def on_pose(self, m):
        p, q = m.pose.pose.position, m.pose.pose.orientation
        values = (p.x, p.y, q.x, q.y, q.z, q.w)
        if not all(math.isfinite(v) for v in values) or abs(sum(v*v for v in values[2:])-1) > 0.05:
            return
        yaw = math.atan2(2*(q.w*q.z+q.x*q.y), 1-2*(q.y*q.y+q.z*q.z))
        stamp = m.header.stamp.sec+m.header.stamp.nanosec*1e-9
        with self.lock:
            if self.last_stamp is not None and stamp < self.last_stamp-1:
                self.generation += 1
            self.last_stamp = stamp
            self.pose_input = (Pose(p.x, p.y, yaw), time.monotonic(), stamp)

    def poll(self, sock, is_map):
        for _ in range(64):
            try:
                raw, _ = sock.recvfrom(65536)
            except BlockingIOError:
                return
            try:
                if is_map:
                    # Keep inflation and distance-field work off the publishing
                    # timer. Validate the cheap envelope here; the worker fully
                    # validates/decompresses the frame before refreshing liveness.
                    if not HEADER.size <= len(raw) <= 65507:
                        raise ValueError("invalid OLM2 size")
                    header = HEADER.unpack_from(raw)
                    if header[0] != b"OLM2":
                        raise ValueError("invalid OLM2 magic")
                    seq, value = header[1], raw
                else:
                    value = decode(raw)
                if not is_map and value["type"] not in ("task", "stop", "heartbeat", "reset_home", "reverse_result"):
                    raise ValueError("wrong contract direction")
            except (ValueError, KeyError) as e:
                self.get_logger().warning(f"rejected UDP: {e}", throttle_duration_sec=5)
                continue
            now = time.monotonic()
            with self.lock:
                if is_map:
                    if self.last_seq is not None and seq < self.last_seq:
                        self.generation += 1
                    self.last_seq = seq
                    # Preserve a full grid until the worker consumes it; a later
                    # pose-only frame must not overwrite the only queued map.
                    self.pending.append(("map", value, now, 0))
                else:
                    if value["type"] in ("task", "stop"):
                        self.generation += 1
                        self.output = None
                    if len(self.pending) == self.pending.maxlen:
                        self.output = None
                        self.generation += 1
                        self.pending.clear()
                        value = {"v": 1, "type": "stop"}
                    self.pending.append(("edge", value, now, int(time.time()*1000)))

    def work(self):
        last_pose = None
        while self.running:
            started = time.monotonic()
            with self.lock:
                pose, generation = self.pose_input, self.generation
                inputs = list(self.pending)
                self.pending.clear()
            try:
                if pose is not None and pose is not last_pose:
                    self.nav.update_pose(*pose)
                    last_pose = pose
                for source, value, arrival, unix_ms in inputs:
                    if source == "map":
                        try:
                            frame = decode_olm2(value)
                        except ValueError as e:
                            self.get_logger().warning(f"rejected UDP: {e}", throttle_duration_sec=5)
                            continue
                        self.nav.update_map(frame, arrival)
                        with self.lock:
                            self.map_input = arrival
                    elif source == "session":
                        self.nav.session_changed(time.monotonic())
                    else:
                        self.nav.receive(value, arrival, unix_ms)
                now, unix_ms = time.monotonic(), int(time.time()*1000)
                command = self.nav.tick(now, unix_ms)
                messages = self.nav.messages(now, unix_ms)
                if self.nav.mission_seq != self.last_mission_seq:
                    self.last_mission_seq = self.nav.mission_seq
                    line = self.nav.decision_log()
                    if line:
                        self.get_logger().info(line)
                if self.nav.state != self.last_state:
                    self.get_logger().info(f"state {self.last_state} -> {self.nav.state}")
                    self.last_state = self.nav.state
                if self.nav.junction_decision != self.last_junction_decision:
                    self.last_junction_decision = self.nav.junction_decision
                    if self.last_junction_decision:
                        self.get_logger().info(self.last_junction_decision)
                # A slow plan cannot create a fresh-looking drive command.
                with self.lock:
                    self.output = (command, started, generation)
                for m in messages:
                    if self.dry_run and m["type"] == "mission":
                        continue
                    self.tx.sendto(encode(m), self.destination)
                    if m["type"] == "request":
                        self.get_logger().warning(f"request {m['kind']} id={m['request_id']}: {m['reason']}")
                self.get_logger().info(
                    f"state={self.nav.state} heading={command.heading:.3f} speed={command.speed:.3f} "
                    f"clearance={self.nav.path.clearance if self.nav.path else '-'} recoveries={self.nav.recoveries} "
                    f"dry_run={self.dry_run}", throttle_duration_sec=1)
            except Exception as e:
                self.get_logger().error(f"navigation worker failed: {e}")
                with self.lock:
                    self.output = None
                # Fail the process so systemd's on-failure policy can restart it.
                self.running = False
                return
            remaining = 0.05-(time.monotonic()-started)
            if remaining > 0:
                time.sleep(remaining)

    def control(self):
        try:
            with open(self.session_file, encoding="ascii") as f:
                token = int(f.read(32))
            if self.session_token is not None and token != self.session_token:
                with self.lock:
                    self.generation += 1
                    self.output = None
                    self.pending.append(("session", token, time.monotonic(), 0))
            self.session_token = token
        except (OSError, ValueError):
            pass
        self.poll(self.edge_sock, False)
        self.poll(self.map_sock, True)
        now = time.monotonic()
        with self.lock:
            output, pose, mapper, generation = self.output, self.pose_input, self.map_input, self.generation
        data = [0.0, 0.0, 0.0]
        reason = gate_reason(output, generation, pose, mapper, now)
        if reason is None:
            cmd = output[0]
            data = [float(cmd.heading), float(cmd.speed), float(cmd.valid and not self.dry_run and self.nav.explore_mode != "mission")]
            reason = "neutral" if data[2] != 1.0 else None
        self.pub.publish(Float32MultiArray(data=data))
        # 1 Hz field diagnostics: share of valid drive commands and the last reason one was not.
        stats = self.__dict__.setdefault("gate_stats", [0, 0, "-", now])
        stats[0] += 1
        stats[1] += int(reason is None)
        if reason is not None:
            stats[2] = reason
        if now - stats[3] >= 1.0:
            self.get_logger().info(f"cmd valid {stats[1]}/{stats[0]} last_not_valid={stats[2]} state={self.nav.state}")
            self.__dict__["gate_stats"] = [0, 0, "-", now]
        self.enable_pub.publish(Bool(data=drive_enabled(self.dry_run, self.running, self.nav.state, self.nav.explore_mode)))
        if not self.running:
            raise RuntimeError("navigation worker stopped")

    def close(self):
        self.running = False
        self.planner_pool.shutdown(wait=False, cancel_futures=True)
        if rclpy.ok():
            self.pub.publish(Float32MultiArray(data=[0.0, 0.0, 0.0]))
            self.enable_pub.publish(Bool(data=False))
        for sock in (self.edge_sock, self.map_sock, self.tx):
            sock.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--dry-run", action="store_true", help="force dry-run even if ROS parameter is false")
    args, ros_args = parser.parse_known_args()
    # ROS_DOMAIN_ID and ROS_LOCALHOST_ONLY are inherited, as in orgcs_local_map.
    rclpy.init(args=ros_args)
    node = None
    try:
        node = NavNode(args.dry_run)
        rclpy.spin(node)
    except (KeyboardInterrupt, rclpy.executors.ExternalShutdownException):
        pass
    finally:
        if node is not None:
            node.close()
            node.destroy_node()
        if rclpy.ok():
            rclpy.shutdown()


if __name__ == "__main__":
    main()
