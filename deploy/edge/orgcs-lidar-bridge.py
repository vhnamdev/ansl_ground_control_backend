#!/usr/bin/env python3
"""Window and downsample ROS PointCloud2 data into local OL2D datagrams."""

import argparse
import os
import socket
import struct
import sys

import numpy as np


MAGIC = b"OL2D"


def filter_points(xyz, z_min, z_max, min_range, max_range):
    """Return finite x/y points inside the configured height/range volume."""
    xyz = np.asarray(xyz)
    ranges = np.hypot(xyz[:, 0], xyz[:, 1])
    keep = (
        np.isfinite(xyz).all(axis=1)
        & (xyz[:, 2] >= z_min)
        & (xyz[:, 2] <= z_max)
        & (ranges >= min_range)
        & (ranges <= max_range)
    )
    return xyz[keep, :2]


def prepare_points(points_xy, voxel, max_points, rng=None):
    """Voxel-dedupe and cap a window of x/y points."""
    points_xy = np.asarray(points_xy, dtype=np.float32).reshape((-1, 2))
    if not len(points_xy):
        return points_xy
    cells = np.floor(points_xy / voxel).astype(np.int32)
    _, indices = np.unique(cells, axis=0, return_index=True)
    points_xy = points_xy[np.sort(indices)]
    if len(points_xy) > max_points:
        rng = rng or np.random.default_rng()
        points_xy = points_xy[rng.choice(len(points_xy), max_points, replace=False)]
    return points_xy


def pack_scan(points_xy, source_points, range_max_m):
    """Encode one OL2D datagram with signed centimetre coordinates."""
    centimetres = np.rint(np.asarray(points_xy) * 100.0)
    centimetres = np.clip(centimetres, -32768, 32767).astype("<i2", copy=False)
    return struct.pack("<4sIf", MAGIC, min(int(source_points), 0xFFFFFFFF), range_max_m) + centimetres.tobytes()


def self_test():
    xyz = np.array(
        [
            [1.001, 0.001, 0.0],
            [1.019, 0.019, 0.1],  # same 5 cm voxel
            [2.0, -1.0, 1.2],
            [0.1, 0.0, 0.0],  # below minimum range
            [3.0, 0.0, 2.0],  # above z band
            [np.nan, 1.0, 0.0],
        ],
        dtype=np.float32,
    )
    filtered = filter_points(xyz, -0.35, 1.2, 0.35, 20.0)
    points = prepare_points(filtered, 0.05, 3000, np.random.default_rng(1))
    assert points.shape == (2, 2), points
    packet = pack_scan(points, len(xyz), 20.0)
    magic, source_points, range_max = struct.unpack("<4sIf", packet[:12])
    assert magic == MAGIC
    assert source_points == 6
    assert range_max == 20.0
    decoded = np.frombuffer(packet[12:], dtype="<i2").reshape((-1, 2))
    assert decoded.tolist() == [[100, 0], [200, -100]], decoded
    print("orgcs-lidar-bridge self-test passed")


def env(name, default):
    return os.environ.get(name, default)


def parse_args(argv):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--self-test", action="store_true")
    parser.add_argument("--topic", default=env("ORGCS_LIDAR_TOPIC", "/livox/lidar"))
    parser.add_argument("--udp", default=env("ORGCS_LIDAR_UDP_TARGET", "127.0.0.1:47800"))
    parser.add_argument("--z-min", type=float, default=float(env("ORGCS_LIDAR_Z_MIN", "-0.35")))
    parser.add_argument("--z-max", type=float, default=float(env("ORGCS_LIDAR_Z_MAX", "1.2")))
    parser.add_argument("--min-range", type=float, default=float(env("ORGCS_LIDAR_MIN_RANGE", "0.35")))
    parser.add_argument("--max-range", type=float, default=float(env("ORGCS_LIDAR_MAX_RANGE", "20")))
    parser.add_argument("--voxel", type=float, default=float(env("ORGCS_LIDAR_VOXEL", "0.05")))
    parser.add_argument("--max-points", type=int, default=int(env("ORGCS_LIDAR_MAX_POINTS", "3000")))
    parser.add_argument("--window", type=float, default=float(env("ORGCS_LIDAR_WINDOW", "0.2")))
    return parser.parse_args(argv)


def pointcloud_xyz(message):
    """Read x/y/z using PointCloud2 field offsets and point/row strides."""
    fields = {field.name: field for field in message.fields}
    if not all(name in fields for name in ("x", "y", "z")):
        raise ValueError("PointCloud2 has no x/y/z fields")
    byte_order = ">" if message.is_bigendian else "<"
    formats = {7: "f4", 8: "f8"}  # PointField.FLOAT32 / FLOAT64
    try:
        dtype = np.dtype(
            {
                "names": ["x", "y", "z"],
                "formats": [byte_order + formats[fields[name].datatype] for name in ("x", "y", "z")],
                "offsets": [fields[name].offset for name in ("x", "y", "z")],
                "itemsize": message.point_step,
            }
        )
    except KeyError as error:
        raise ValueError("x/y/z fields must be float32 or float64") from error
    rows = []
    raw = memoryview(message.data)
    for row in range(message.height):
        start = row * message.row_step
        rows.append(np.frombuffer(raw[start : start + message.width * message.point_step], dtype=dtype, count=message.width))
    values = np.concatenate(rows) if rows else np.empty(0, dtype=dtype)
    return np.column_stack((values["x"], values["y"], values["z"]))


def run_bridge(args):
    import rclpy
    from rclpy.executors import ExternalShutdownException
    from rclpy.node import Node
    from rclpy.qos import DurabilityPolicy, HistoryPolicy, QoSProfile, ReliabilityPolicy
    from sensor_msgs.msg import PointCloud2
    import sensor_msgs_py  # noqa: F401 - verifies the runtime ROS point-cloud dependency

    if args.window <= 0 or args.voxel <= 0 or args.max_points <= 0:
        raise ValueError("window, voxel and max-points must be positive")
    if args.z_min > args.z_max or args.min_range < 0 or args.max_range <= args.min_range:
        raise ValueError("invalid z or range limits")
    host, separator, port = args.udp.rpartition(":")
    if not separator or not host:
        raise ValueError("--udp must be host:port")
    target = (host, int(port))

    class LidarBridge(Node):
        def __init__(self):
            super().__init__("orgcs_lidar_bridge")
            self.socket = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            self.window_points = []
            self.source_points = 0
            qos = QoSProfile(
                history=HistoryPolicy.KEEP_LAST,
                depth=1,
                reliability=ReliabilityPolicy.BEST_EFFORT,
                durability=DurabilityPolicy.VOLATILE,
            )
            self.create_subscription(PointCloud2, args.topic, self.on_cloud, qos)
            self.create_timer(args.window, self.flush)

        def on_cloud(self, message):
            try:
                xyz = pointcloud_xyz(message)
                self.source_points += len(xyz)
                filtered = filter_points(xyz, args.z_min, args.z_max, args.min_range, args.max_range)
                if len(filtered):
                    self.window_points.append(filtered)
            except (TypeError, ValueError) as error:
                self.get_logger().debug(str(error))

        def flush(self):
            source_points = self.source_points
            points = np.concatenate(self.window_points) if self.window_points else np.empty((0, 2), dtype=np.float32)
            self.window_points = []
            self.source_points = 0
            points = prepare_points(points, args.voxel, args.max_points)
            self.socket.sendto(pack_scan(points, source_points, args.max_range), target)

        def destroy_node(self):
            self.socket.close()
            return super().destroy_node()

    rclpy.init(args=None)
    node = LidarBridge()
    try:
        rclpy.spin(node)
    except (KeyboardInterrupt, ExternalShutdownException):
        pass
    finally:
        node.destroy_node()
        rclpy.try_shutdown()


def main(argv=None):
    args = parse_args(sys.argv[1:] if argv is None else argv)
    if args.self_test:
        self_test()
        return 0
    run_bridge(args)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
