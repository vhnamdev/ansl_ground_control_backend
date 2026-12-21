"""Exercise the real thin adapter seams without importing ROS or opening sockets."""
import ast
from collections import deque
from pathlib import Path
import threading
from types import SimpleNamespace
import unittest

from core.follower import Command
from core.grid import HEADER

ROOT = Path(__file__).resolve().parents[1]


def method(path, class_name, name, namespace):
    tree = ast.parse(path.read_text())
    cls = next(n for n in tree.body if isinstance(n, ast.ClassDef) and n.name == class_name)
    fn = next(n for n in cls.body if isinstance(n, ast.FunctionDef) and n.name == name)
    exec(compile(ast.Module(body=[fn], type_ignores=[]), str(path), "exec"), namespace)
    return namespace[name]


def module_level(path, names):
    """Exec selected top-level defs/assignments of a ROS module without importing rclpy."""
    tree = ast.parse(path.read_text())
    body = [n for n in tree.body if (isinstance(n, ast.FunctionDef) and n.name in names) or
            (isinstance(n, ast.Assign) and any(getattr(t, "id", None) in names for t in n.targets))]
    namespace = {}
    exec(compile(ast.Module(body=body, type_ignores=[]), str(path), "exec"), namespace)
    return namespace


GUIDED = module_level(ROOT / "node.py", {"DRIVING_STATES", "drive_enabled", "gate_reason"})


class AdapterTests(unittest.TestCase):
    def test_guided_lease_only_while_driving_and_never_in_dry_run(self):
        enabled = GUIDED["drive_enabled"]
        for state in ("planning", "driving", "recovering", "returning"):
            self.assertTrue(enabled(False, True, state))
            self.assertFalse(enabled(True, True, state))
            self.assertFalse(enabled(False, False, state))
        for state in ("idle", "holding", "waiting", "junction"):
            self.assertFalse(enabled(False, True, state))

    def test_publisher_watchdogs_stop_generation_and_dry_run(self):
        clock = SimpleNamespace(now=0)
        publish = method(ROOT / "node.py", "NavNode", "control", {
            "time": SimpleNamespace(monotonic=lambda: clock.now),
            "Float32MultiArray": lambda **kw: kw["data"],
            "Bool": lambda **kw: kw["data"],
            "drive_enabled": GUIDED["drive_enabled"],
            "gate_reason": GUIDED["gate_reason"],
        })
        leases = []
        sent = []
        adapter = SimpleNamespace(
            session_file="/tmp/orgcs-nav-test-no-session-file", session_token=None,
            poll=lambda *args: None, edge_sock=None, map_sock=None,
            lock=threading.Lock(), pending=deque(), output=(Command(.1, .25), 0, 1),
            pose_input=(None, 0, None), map_input=0, generation=1, dry_run=True,
            running=True, pub=SimpleNamespace(publish=sent.append),
            enable_pub=SimpleNamespace(publish=leases.append), nav=SimpleNamespace(state="driving", explore_mode="guided"),
            get_logger=lambda: SimpleNamespace(info=lambda *a, **k: None))
        publish(adapter)
        self.assertEqual(sent[-1], [.1, .25, 0.0])
        self.assertFalse(leases[-1])  # dry-run never grants the guided lease
        adapter.dry_run = False
        publish(adapter)
        self.assertEqual(sent[-1], [.1, .25, 1.0])
        adapter.output = (Command(.1, -.15), 0, 1)
        publish(adapter)
        self.assertEqual(sent[-1], [.1, -.15, 1.0])
        adapter.dry_run = True
        publish(adapter)
        self.assertEqual(sent[-1], [.1, -.15, 0.0])
        self.assertFalse(leases[-1])
        adapter.dry_run = False
        adapter.nav.explore_mode = "mission"
        publish(adapter)
        self.assertEqual(sent[-1][2], 0.0)
        self.assertFalse(leases[-1])
        adapter.nav.explore_mode = "guided"
        adapter.generation = 2
        publish(adapter)
        self.assertEqual(sent[-1], [0, 0, 0])
        adapter.generation = 1
        clock.now = .351
        publish(adapter)
        self.assertEqual(sent[-1], [0, 0, 0])
        clock.now = .5
        adapter.output = (Command(.1, .25), .5, 1)
        for stale in ("pose", "map"):
            clock.now = .5 if stale == "pose" else 1.5
            adapter.output = (Command(.1, .25), clock.now, 1)
            adapter.pose_input = (None, 0 if stale == "pose" else clock.now, None)
            adapter.map_input = 0 if stale == "map" else clock.now
            publish(adapter)
            self.assertEqual(sent[-1], [0, 0, 0])

    def test_map_poll_queues_raw_frame_without_decoding_on_publish_timer(self):
        raw = HEADER.pack(b"OLM2", 19, .1, 0, 0, 0, 0, 1, 2, 3)
        packets = deque([raw])
        def recv(_):
            if packets:
                return packets.popleft(), ("127.0.0.1", 47805)
            raise BlockingIOError
        poll = method(ROOT / "node.py", "NavNode", "poll", {
            "HEADER": HEADER, "time": SimpleNamespace(monotonic=lambda: 1),
        })
        adapter = SimpleNamespace(lock=threading.Lock(), last_seq=None, generation=0,
                                  pending=deque(maxlen=256), map_input=None)
        poll(adapter, SimpleNamespace(recvfrom=recv), True)
        self.assertEqual(adapter.pending[0], ("map", raw, 1, 0))
        self.assertIsNone(adapter.map_input, "only fully validated frames refresh liveness")

    def test_optional_mapper_destination_and_independent_send_errors(self):
        send = method(ROOT.parent / "orgcs_local_map/orgcs_local_map.py", "LocalMap", "_send", {})
        primary, secondary, sent = ("127.0.0.1", 47802), ("127.0.0.1", 47805), []
        mapper = SimpleNamespace(addr=primary, nav_addr=None,
                                 sock=SimpleNamespace(sendto=lambda b, addr: sent.append((b, addr))))
        send(mapper, b"OLM2")
        self.assertEqual(sent, [(b"OLM2", primary)])
        sent.clear()
        mapper.nav_addr = secondary
        send(mapper, b"pose-only")
        self.assertEqual(sent, [(b"pose-only", primary), (b"pose-only", secondary)])
        sent.clear()
        def fail_primary(b, addr):
            if addr == primary:
                raise OSError("test")
            sent.append((b, addr))
        mapper.sock.sendto = fail_primary
        mapper.get_logger = lambda: SimpleNamespace(warn=lambda *args, **kwargs: None)
        send(mapper, b"full-grid")
        self.assertEqual(sent, [(b"full-grid", secondary)])


if __name__ == "__main__":
    unittest.main()
