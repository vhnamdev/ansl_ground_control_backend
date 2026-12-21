#!/usr/bin/env python3
"""Onboard field logger (runs on each UGV NUC as orgcs-fieldlog.service).

Records, without deserialising (raw bytes, low CPU), into ~/field-data/auto/<YYYYMMDD>/<HHMMSS>/:
  /nuc_ca/* (CA status, clearance, heading offset, speed limit, markers), /Odometry (FAST-LIO),
  /orgcs_nav/* and /livox/lidar throttled to LIDAR_HZ. A new bag starts every SPLIT_S seconds;
  the oldest day folders are deleted when the total exceeds CAP_GB. Topics that appear later
  (LiDAR / CA started after boot) are picked up by a rescan every RESCAN_S seconds.
Times are ROS (system, NTP) time = UTC, so bags line up with the PX4 ulogs (GPS UTC).
"""
import os, shutil, signal, time
from datetime import datetime
from pathlib import Path

import rclpy
from rclpy.node import Node
from rclpy.qos import QoSProfile, ReliabilityPolicy, HistoryPolicy
import rosbag2_py

ROOT = Path(os.environ.get("FIELDLOG_DIR", str(Path.home() / "field-data" / "auto")))
KEEP = ("/nuc_ca/", "/Odometry", "/orgcs_nav/", "/livox/lidar")
LIDAR = "/livox/lidar"
LIDAR_HZ = float(os.environ.get("FIELDLOG_LIDAR_HZ", "2"))
SPLIT_S = int(os.environ.get("FIELDLOG_SPLIT_S", "600"))
RESCAN_S = 5.0
CAP_GB = float(os.environ.get("FIELDLOG_CAP_GB", "20"))


def prune():
    days = sorted(p for p in ROOT.glob("2*") if p.is_dir())
    size = lambda p: sum(f.stat().st_size for f in p.rglob("*") if f.is_file())
    total = sum(size(d) for d in days)
    while days and total > CAP_GB * 1e9:
        d = days.pop(0)
        total -= size(d)
        shutil.rmtree(d, ignore_errors=True)


class FieldLog(Node):
    def __init__(self):
        super().__init__("orgcs_fieldlog")
        self.qos = QoSProfile(depth=50, reliability=ReliabilityPolicy.BEST_EFFORT, history=HistoryPolicy.KEEP_LAST)
        self.writer, self.opened, self.subs, self.types = None, 0.0, {}, {}
        self.last_lidar = 0.0
        self.create_timer(RESCAN_S, self.rescan)
        self.rescan()

    def open_bag(self):
        if self.writer is not None:
            del self.writer
        now = datetime.now()
        d = ROOT / now.strftime("%Y%m%d")
        d.mkdir(parents=True, exist_ok=True)
        prune()
        w = rosbag2_py.SequentialWriter()
        w.open(rosbag2_py.StorageOptions(uri=str(d / now.strftime("%H%M%S")), storage_id="sqlite3"),
               rosbag2_py.ConverterOptions("cdr", "cdr"))
        for t, ty in self.types.items():
            w.create_topic(rosbag2_py.TopicMetadata(name=t, type=ty, serialization_format="cdr"))
        self.writer, self.opened = w, time.monotonic()
        self.get_logger().info(f"bag {d / now.strftime('%H%M%S')} ({len(self.types)} topics)")

    def rescan(self):
        if self.writer is not None and time.monotonic() - self.opened > SPLIT_S:
            self.open_bag()
        for name, types in self.get_topic_names_and_types():
            if name in self.subs or not name.startswith(KEEP) or not types:
                continue
            self.types[name] = types[0]
            if self.writer is None:
                self.open_bag()
            else:
                self.writer.create_topic(rosbag2_py.TopicMetadata(name=name, type=types[0], serialization_format="cdr"))
            msg_type = self._load(types[0])
            self.subs[name] = self.create_subscription(msg_type, name, lambda m, n=name: self.on_msg(n, m), self.qos, raw=True)
            self.get_logger().info(f"recording {name} [{types[0]}]")

    @staticmethod
    def _load(type_name):
        pkg, _, msg = type_name.split("/")
        mod = __import__(f"{pkg}.msg", fromlist=[msg])
        return getattr(mod, msg)

    def on_msg(self, name, raw):
        now = time.time()
        if name == LIDAR:
            if now - self.last_lidar < 1.0 / LIDAR_HZ:
                return
            self.last_lidar = now
        if self.writer is not None:
            self.writer.write(name, raw, self.get_clock().now().nanoseconds)


def main():
    rclpy.init()
    node = FieldLog()
    signal.signal(signal.SIGTERM, lambda *_: rclpy.shutdown())
    try:
        rclpy.spin(node)
    except Exception:
        pass
    finally:
        node.writer = None


if __name__ == "__main__":
    main()
