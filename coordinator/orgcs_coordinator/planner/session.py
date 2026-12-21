"""In-memory sessions: team, area, goals, plan tree, issued proposals. TTL 2 h, at most 50."""
import threading
import time
import uuid
from dataclasses import dataclass, field

TTL = 2 * 3600
MAX_SESSIONS = 50
MAX_ROOTS = 20
LIVE = ('proposed', 'active')                       # a robot is (or is about to be) working on it
TERMINAL = ('done', 'failed', 'superseded', 'cancelled', 'blocked')


@dataclass
class Node:
    id: str
    label: str
    kind: str                                       # goal | method | task | wait
    status: str = 'pending'
    parent: object = None
    children: list = field(default_factory=list)
    tool: str = ''
    robot_id: str = ''
    pid: str = ''                                   # proposal id
    redo: dict = None                               # how to re-plan this task: {method, ...}
    exclude: set = field(default_factory=set)       # robots that already failed this task
    replaced: bool = False                          # a successor exists; ignored when deriving the parent status
    goal: object = None
    dest: tuple = None                              # go_to: (lat, lon, target arg), to re-route around new obstacles
    path: list = None                               # go_to: A* waypoints [[lat, lon], ...]


@dataclass
class Goal:
    id: str
    name: str
    args: dict
    constraints: dict
    status: str = 'active'                          # active | cancelled | superseded
    node: Node = None


class Session:
    def __init__(self, team, area, mode='explore', explore_radius_m=200.):
        self.id = uuid.uuid4().hex[:16]
        self.team, self.area = team, area
        self.mode, self.explore_radius_m = mode, explore_radius_m      # explore | known
        self.goals, self.roots, self.proposals = [], [], {}
        self.nodes, self.seen = {}, set()
        self.targets = {}                           # target id -> respond Node
        self.options, self.options_pub = {}, []     # plan options B/C of the last interpret (planner/options.py)
        self.map = None                             # GridMap, built once the area is known
        self.last_used, self.lang = time.time(), 'en'
        self._p = self._n = self._g = 0

    def next_pid(self):
        self._p += 1
        return f'p{self._p}'

    def node(self, label, kind, parent=None, **kw):
        self._n += 1
        n = Node(f'n{self._n}', label, kind, parent=parent, **kw)
        self.nodes[n.id] = n
        if parent is not None:
            parent.children.append(n)
        else:
            self.roots.append(n)
            del self.roots[:-MAX_ROOTS]
        return n

    def goal(self, name, args, constraints):
        self._g += 1
        g = Goal(f'g{self._g}', name, args, constraints)
        self.goals.append(g)
        return g

    def tasks(self):
        return [n for n in self.nodes.values() if n.kind == 'task']


class Store:
    def __init__(self, ttl=TTL, cap=MAX_SESSIONS, clock=time.time):
        self.ttl, self.cap, self.clock, self.d = ttl, cap, clock, {}
        self.lock = threading.RLock()

    def create(self, team, area, mode='explore', explore_radius_m=200.):
        with self.lock:
            now = self.clock()
            for k in [k for k, s in self.d.items() if now - s.last_used > self.ttl]:
                del self.d[k]
            while len(self.d) >= self.cap:
                del self.d[min(self.d, key=lambda k: self.d[k].last_used)]
            s = Session(team, area, mode, explore_radius_m)
            s.last_used = now
            self.d[s.id] = s
            return s

    def get(self, sid):
        with self.lock:
            s = self.d.get(sid)
            if s is None or self.clock() - s.last_used > self.ttl:
                self.d.pop(sid, None)
                raise KeyError(sid)
            s.last_used = self.clock()
            return s
