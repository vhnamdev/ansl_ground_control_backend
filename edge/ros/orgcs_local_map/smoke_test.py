"""rclpy smoke test: run with `ROS_DOMAIN_ID=87 ROS_LOCALHOST_ONLY=1 python3 smoke_test.py` after sourcing ROS."""
import socket
import subprocess
import sys
import time

import numpy as np
import rclpy
from nav_msgs.msg import Odometry
from sensor_msgs.msg import PointCloud2, PointField

from local_map_core import decode_datagram
from test_local_map_core import room

rx = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
rx.bind(("127.0.0.1", 47811))
rx.settimeout(0.05)
node = subprocess.Popen([sys.executable, "orgcs_local_map.py", "--ros-args", "-p", "udp_port:=47811"])
rclpy.init()
n = rclpy.create_node("smoke")
cp = n.create_publisher(PointCloud2, "/cloud_registered", 10)
op = n.create_publisher(Odometry, "/Odometry", 10)
pts = np.column_stack([room(), np.ones(len(room()))]).astype(np.float32)
c = PointCloud2()
c.header.frame_id = "camera_init"
c.height, c.width, c.point_step = 1, len(pts), 16
c.row_step = c.point_step * c.width
c.fields = [PointField(name=k, offset=4 * i, datatype=7, count=1) for i, k in enumerate("xyzi")]
c.data = pts.tobytes()
o = Odometry()
o.pose.pose.position.x = 1.0
o.pose.pose.orientation.z, o.pose.pose.orientation.w = 0.7071068, 0.7071068  # yaw 90 deg
got_pose = got_map = None
t0 = time.time()
while time.time() - t0 < 8 and not (got_pose and got_map):
    c.header.stamp = o.header.stamp = n.get_clock().now().to_msg()
    op.publish(o)
    cp.publish(c)
    try:
        d = decode_datagram(rx.recv(70000))
        if d["w"]:
            got_map = d
        else:
            got_pose = d
    except socket.timeout:
        pass
node.terminate()
assert got_pose and got_map, (got_pose, got_map)
print("pose frame:", got_pose["pose"], "seq", got_pose["seq"])
m = got_map
print("map: seq", m["seq"], "res", m["res"], "size", m["w"], "x", m["h"], "pose", m["pose"])
assert abs(m["pose"][0] - 1.0) < 1e-4 and abs(m["pose"][2] - 1.5708) < 1e-3
cy, cx = int(-m["oy"] / m["res"]), int((1.0 - m["ox"]) / m["res"])
assert m["cells"][cy, cx] == 1 and (m["cells"] == 2).sum() > 100
print("SMOKE OK: robot cell free, occupied cells =", int((m["cells"] == 2).sum()))
