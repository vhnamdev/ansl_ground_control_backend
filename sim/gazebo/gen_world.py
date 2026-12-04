#!/usr/bin/env python3
"""Generate the Gazebo (Fortress) world for the Team rescue scenario from
deploy/seed/sim-fleet.json, the single source of truth shared with the Go
simulator.

World frame: origin = fleet home, x = east, y = north (ENU, metres), the same
projection as backend/internal/geo.ToENU.

Look: Fuel robot/prop meshes + ambientCG PBR textures from sim/gazebo/models (fetch_assets.sh).
Physics stays primitive: robots keep their old collision boxes/wheels, buildings keep one box per
footprint edge, and every prop/road/victim is visual-only so the GCS map matches what blocks robots.

Usage: gen_world.py [--fleet deploy/seed/sim-fleet.json] [--out sim/gazebo/build/team.sdf]
"""
import argparse
import json
import math
import os
import random
import sys

EARTH_R = 6371008.8
BUILDING_H = 10.0
WALL_T = 0.6
UAV_REST_Z = 0.07  # base-link z when the quadcopter rests on its skids; bridge.py subtracts it
HERE = os.path.dirname(os.path.abspath(__file__))
MODELS = os.path.join(HERE, "models")  # Fuel meshes + PBR textures, fetched by fetch_assets.sh
MESH_DIR = "meshes"  # generated OBJ files (buildings, ground, roads), next to the output SDF


def model_name(robot_id):
    # ROS 2 topic names cannot contain '-', and bridge.py reuses gz topic names.
    return robot_id.replace("-", "_")


def to_enu(home, lat, lon):
    n = math.radians(lat - home[0]) * EARTH_R
    e = math.radians(lon - home[1]) * EARTH_R * math.cos(math.radians(home[0]))
    return e, n


def robot_pose(r):
    """Spawn pose (x, y, yaw) of a robot in the world frame."""
    return r.get("offset_east_m", 0.0), r.get("offset_north_m", 0.0), math.radians(90 - r.get("heading_deg", 0.0))


# ---------------------------------------------------------------- SDF helpers

def inertial(mass, ixx, iyy, izz):
    return (f"<inertial><mass>{mass}</mass><inertia><ixx>{ixx}</ixx><iyy>{iyy}</iyy><izz>{izz}</izz>"
            "<ixy>0</ixy><ixz>0</ixz><iyz>0</iyz></inertia></inertial>")


def material(r, g, b, a=1.0, spec=0.1, emissive=None):
    em = f"<emissive>{emissive}</emissive>" if emissive else ""
    return (f"<material><ambient>{r} {g} {b} {a}</ambient><diffuse>{r} {g} {b} {a}</diffuse>"
            f"<specular>{spec} {spec} {spec} 1</specular>{em}</material>")


def tex(name, tint=1.0):
    """PBR material from a fetched ambientCG folder (models/tex_<name>)."""
    d = os.path.join(MODELS, f"tex_{name}")
    f = {k: next((os.path.join(d, x) for x in sorted(os.listdir(d)) if k in x), "") for k in ("Color", "NormalGL", "Roughness")}
    return (f"<material><diffuse>{tint} {tint} {tint} 1</diffuse><specular>0.2 0.2 0.2 1</specular><pbr><metal>"
            f"<albedo_map>{f['Color']}</albedo_map><normal_map>{f['NormalGL']}</normal_map>"
            f"<roughness_map>{f['Roughness']}</roughness_map><metalness>0</metalness></metal></pbr></material>")


def mesh(rel, scale=(1, 1, 1)):
    return (f"<geometry><mesh><uri>{os.path.join(MODELS, rel)}</uri>"
            f"<scale>{scale[0]} {scale[1]} {scale[2]}</scale></mesh></geometry>")


def box_inertia(m, x, y, z):
    return inertial(m, m * (y * y + z * z) / 12, m * (x * x + z * z) / 12, m * (x * x + y * y) / 12)


def static_model(name, x, y, z, yaw, visuals, roll=0.0, pitch=0.0):
    return (f"<model name='{name}'><static>true</static><pose>{x:.2f} {y:.2f} {z:.3f} {roll:.4f} {pitch:.4f} {yaw:.4f}</pose>"
            f"<link name='link'>{visuals}</link></model>")


def prop(name, rel, x, y, yaw=0.0, scale=1.0, z=0.0, mat="", roll=0.0, pitch=0.0):
    return static_model(name, x, y, z, yaw, f"<visual name='v'>{mesh(rel, (scale,) * 3)}{mat}</visual>", roll, pitch)


def tree(name, kind, x, y, yaw, scale):
    """Fuel oak/pine: the .dae has no embedded textures (Ogre 1 scripts), so bind PBR albedo maps per submesh."""
    d = f"{kind}_tree"
    leaf = "branch_diffuse.png" if kind == "oak" else "branch_2_diffuse.png"
    vis = "".join(
        f"<visual name='{sub.lower()}'><geometry><mesh><uri>{MODELS}/{d}/meshes/{d}.dae</uri><scale>{scale} {scale} {scale}</scale>"
        f"<submesh><name>{sub}</name></submesh></mesh></geometry><material>{'<double_sided>true</double_sided>' if sub == 'Branch' else ''}"
        f"<diffuse>1 1 1 1</diffuse><pbr><metal><albedo_map>{MODELS}/{d}/materials/textures/{tx}</albedo_map></metal></pbr></material></visual>"
        for sub, tx in (("Branch", leaf), ("Bark", "bark_diffuse.png")))
    return static_model(name, x, y, 0, yaw, vis)


# ---------------------------------------------------------------- generated meshes (OBJ)

class Obj:
    """Tiny OBJ writer: quads/tris with explicit normals and UVs (UVs in metres / tile, so textures repeat)."""

    def __init__(self):
        self.v, self.vt, self.vn, self.f = [], [], [], []

    def face(self, pts, uvs, n):
        self.vn.append(n)
        ni = len(self.vn)
        idx = []
        for p, uv in zip(pts, uvs):
            self.v.append(p)
            self.vt.append(uv)
            idx.append(f"{len(self.v)}/{len(self.vt)}/{ni}")
        self.f.append("f " + " ".join(idx))

    def save(self, path):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w") as fh:
            fh.write("".join(f"v {x:.3f} {y:.3f} {z:.3f}\n" for x, y, z in self.v))
            fh.write("".join(f"vt {u:.4f} {w:.4f}\n" for u, w in self.vt))
            fh.write("".join(f"vn {x:.4f} {y:.4f} {z:.4f}\n" for x, y, z in self.vn))
            fh.write("\n".join(self.f) + "\n")


def mesh_model(name, path, mat, z=0.0):
    return static_model(name, 0, 0, z, 0, f"<visual name='v'><geometry><mesh><uri>{path}</uri></mesh></geometry>{mat}</visual>")


def ccw(pts):
    area = sum(x1 * y2 - x2 * y1 for (x1, y1), (x2, y2) in zip(pts, pts[1:] + pts[:1]))
    return pts if area > 0 else pts[::-1]


def building_meshes(pts, h, wall_tile, roof_tile):
    """Walls (UV = metres along the wall / floor height) and flat roof for a convex CCW footprint."""
    walls, roof = Obj(), Obj()
    u = 0.0
    for (x1, y1), (x2, y2) in zip(pts, pts[1:] + pts[:1]):
        d = math.hypot(x2 - x1, y2 - y1)
        walls.face([(x1, y1, 0), (x2, y2, 0), (x2, y2, h), (x1, y1, h)],
                   [(u / wall_tile, 0), ((u + d) / wall_tile, 0), ((u + d) / wall_tile, h / wall_tile), (u / wall_tile, h / wall_tile)],
                   ((y2 - y1) / d, -(x2 - x1) / d, 0))
        u += d
    for i in range(1, len(pts) - 1):  # fan: footprints are convex (rectangles from the fleet file)
        tri = [pts[0], pts[i], pts[i + 1]]
        roof.face([(x, y, h) for x, y in tri], [(x / roof_tile, y / roof_tile) for x, y in tri], (0, 0, 1))
    return walls, roof


def quad_xy(o, x0, y0, x1, y1, z, tile):
    o.face([(x0, y0, z), (x1, y0, z), (x1, y1, z), (x0, y1, z)],
           [(x0 / tile, y0 / tile), (x1 / tile, y0 / tile), (x1 / tile, y1 / tile), (x0 / tile, y1 / tile)], (0, 0, 1))


# ---------------------------------------------------------------- scene layout (visual only)

# Axis-aligned roads (x0, y0, x1, y1, width) threading between the buildings, and the staging pad the team starts on.
ROADS = [(-400, -155, 600, -155, 9), (-400, -390, 600, -390, 9), (222, -450, 222, 100, 9), (122, -450, 122, 100, 9)]
LOT = (135, -292, 210, -222)
START = (165, -250)  # centre of the team's start area


def seg_dist(px, py, ax, ay, bx, by):
    t = max(0.0, min(1.0, ((px - ax) * (bx - ax) + (py - ay) * (by - ay)) / ((bx - ax) ** 2 + (by - ay) ** 2)))
    return math.hypot(px - ax - t * (bx - ax), py - ay - t * (by - ay))


def in_box(x, y, b, m=0.0):
    return b[0] - m <= x <= b[2] + m and b[1] - m <= y <= b[3] + m


def near_road(x, y, m):
    return any(in_box(x, y, (min(a, c) - w / 2, min(b, d) - w / 2, max(a, c) + w / 2, max(b, d) + w / 2), m) for a, b, c, d, w in ROADS)


def scenery(buildings, victims):
    """Visual-only dressing. Kept off the straight start -> victim corridors and a margin around every building
    (where A* detours), so nothing is drawn on a path the robots will take."""
    rnd = random.Random(7)
    boxes = [(min(p[0] for p in b), min(p[1] for p in b), max(p[0] for p in b), max(p[1] for p in b)) for b in buildings]

    def free(x, y, m=0.0):
        return (all(seg_dist(x, y, *START, *v) > 20 + m for v in victims) and not any(in_box(x, y, b, 16 + m) for b in boxes)
                and not in_box(x, y, LOT, 8 + m))

    out, spots = [], []
    while len(spots) < 130:
        x, y = rnd.uniform(-300, 560), rnd.uniform(-560, 80)
        if free(x, y) and not near_road(x, y, 4) and all(math.hypot(x - a, y - b) > 10 for a, b in spots):
            spots.append((x, y))
    for i, (x, y) in enumerate(spots):
        k = rnd.choice(["oak", "pine"])
        out.append(tree(f"tree_{i}", k, x, y, rnd.uniform(0, 6.28), rnd.uniform(1.0, 1.6) if k == "oak" else rnd.uniform(1.3, 1.9)))
    for ri, (x0, y0, x1, y1, w) in enumerate(ROADS):  # lamp posts on both kerbs every 70 m, alternating kerbs
        horiz = y0 == y1
        for k in range(int((max(x0, x1) - min(x0, x1) if horiz else max(y0, y1) - min(y0, y1)) // 70)):
            for side in ((-1, 1)[k % 2],):
                x, y = (min(x0, x1) + 70 * k, y0 + side * (w / 2 + 1)) if horiz else (x0 + side * (w / 2 + 1), min(y0, y1) + 70 * k)
                if free(x, y):
                    out.append(prop(f"lamp_{ri}_{k}_{side}", "lamp_post/meshes/lamp_post.dae", x, y, (math.pi / 2 if horiz else 0) * side + (0 if horiz else (math.pi if side < 0 else 0))))
    cars = [("hatchback_red/meshes/hatchback.obj", 0.0254), ("suv/meshes/suv.obj", 0.06), ("pickup/meshes/pickup.dae", 1)]
    n = 0
    for ri, (x0, y0, x1, y1, w) in enumerate(ROADS):  # parked cars along the kerbs
        horiz = y0 == y1
        for k in range(6):
            t = rnd.uniform(-380, 560) if horiz else rnd.uniform(-440, 90)
            side = rnd.choice((-1, 1))
            x, y = (t, y0 + side * (w / 2 - 2.0)) if horiz else (x0 + side * (w / 2 - 2.0), t)
            if free(x, y, 6) and not any(math.hypot(x - c[0], y - c[1]) < 9 for c in out_cars(out)):
                m, s = rnd.choice(cars)
                yaw = (0 if side > 0 else math.pi) if horiz else (math.pi / 2 if side > 0 else -math.pi / 2)
                out.append(prop(f"car_{n}", m, x, y, yaw + (math.pi / 2 if "pickup" in m else 0), s))
                n += 1
    # team staging: support vehicles on the south-east corner of the pad, away from both corridors
    out.append(prop("support_pickup", "pickup/meshes/pickup.dae", 202, -284, 0.3 + math.pi / 2))
    out.append(prop("support_suv", "suv/meshes/suv.obj", 196, -275, -0.2, 0.06))
    for i, (x, y) in enumerate([(205, -268), (207, -265), (209, -262)]):
        out.append(prop(f"pad_barrel_{i}", "construction_barrel/meshes/construction_barrel.dae", x, y))
    for i, (x, y) in enumerate([(300, -135), (312, -135)]):  # dumpsters behind building a, north side
        out.append(prop(f"dumpster_{i}", "dumpster/meshes/dumpster.dae", x, y, 0.1 * i))
    for i, x in enumerate((200, 210, 220, 230)):  # road works on the north road
        if free(x, -170):
            out.append(prop(f"barrier_{i}", "jersey_barrier/meshes/jersey_barrier.dae", x, -170, 0.0))
    for i, (x, y) in enumerate([(116, -140), (228, -400), (116, -400)]):
        if free(x, y):
            out.append(prop(f"hydrant_{i}", "fire_hydrant/meshes/fire_hydrant.dae", x, y))
    # collapsed house near victim-2: disaster dressing
    if victims:
        vx, vy = victims[-1]
        out.append(prop("collapsed_house", "collapsed_house/meshes/collapsed_house.dae", vx - 38, vy - 8, 0.5))
    return out


def out_cars(out):
    """(x, y) of already placed cars, parsed back from their model poses."""
    pts = []
    for s in out:
        if s.startswith("<model name='car_"):
            p = s.split("<pose>")[1].split("</pose>")[0].split()
            pts.append((float(p[0]), float(p[1])))
    return pts


def sdf_victim(tid, i, x, y):
    """A person (Rescue Randy mesh) lying or sitting at the target + a tall orange beacon; no collision."""
    if i % 2 == 0:
        body = static_model(f"{tid}_person", x, y, 0.19, 0.6,
                            f"<visual name='v'>{mesh('rescue_randy/meshes/rescue_randy.dae')}"
                            f"<material><diffuse>1 1 1 1</diffuse><pbr><metal><albedo_map>{MODELS}/rescue_randy/materials/textures/rescue_randy_albedo.png</albedo_map>"
                            f"<roughness_map>{MODELS}/rescue_randy/materials/textures/rescue_randy_roughness.png</roughness_map>"
                            f"<metalness_map>{MODELS}/rescue_randy/materials/textures/rescue_randy_metalness.png</metalness_map></metal></pbr></material></visual>",
                            roll=-1.5708)
    else:
        body = static_model(f"{tid}_person", x, y, 0.0, 0.6,
                            f"<visual name='v'><pose>0.1 0.2 -0.62 0 0 0</pose>{mesh('rescue_randy_sitting/meshes/rescue_randy.dae')}</visual>")
    orange = material(1, 0.35, 0, 1, emissive="0.8 0.25 0")
    pole = static_model(f"{tid}_beacon", x + 1.6, y - 1.0, 0, 0,
                        f"<visual name='pole'><pose>0 0 1.75 0 0 0</pose><geometry><cylinder><radius>0.03</radius><length>3.5</length></cylinder></geometry>{material(0.9, 0.9, 0.9)}</visual>"
                        f"<visual name='flag'><pose>0.3 0 3.2 0 0 0</pose><geometry><box><size>0.6 0.02 0.4</size></box></geometry>{orange}</visual>"
                        f"<visual name='bollard'><pose>-1.2 1.0 0.25 0 0 0</pose><geometry><cylinder><radius>0.1</radius><length>0.5</length></cylinder></geometry>{orange}</visual>")
    return body + pole


def sdf_building(oid, pts, idx, bdir):
    """Textured visual mesh + one collision box per footprint edge (robust in DART)."""
    pts = ccw(pts)
    concrete = oid.startswith("wall")
    wtex, wtile = ("concrete", 6.0) if concrete else (("facade_glass", 26.0) if idx % 2 == 0 else ("facade_brick", 21.0))
    walls, roof = building_meshes(pts, BUILDING_H, wtile, 8.0)
    walls.save(os.path.join(bdir, f"{oid}_walls.obj"))
    roof.save(os.path.join(bdir, f"{oid}_roof.obj"))
    col = []
    for i, ((x1, y1), (x2, y2)) in enumerate(zip(pts, pts[1:] + pts[:1])):
        length = math.hypot(x2 - x1, y2 - y1) + WALL_T
        yaw = math.atan2(y2 - y1, x2 - x1)
        col.append(f"<collision name='wall{i}'><pose>{(x1 + x2) / 2:.2f} {(y1 + y2) / 2:.2f} {BUILDING_H / 2} 0 0 {yaw:.4f}</pose>"
                   f"<geometry><box><size>{length:.2f} {WALL_T} {BUILDING_H}</size></box></geometry></collision>")
    vis = (f"<visual name='walls'><geometry><mesh><uri>{os.path.join(bdir, oid + '_walls.obj')}</uri></mesh></geometry>{tex(wtex)}</visual>"
           f"<visual name='roof'><geometry><mesh><uri>{os.path.join(bdir, oid + '_roof.obj')}</uri></mesh></geometry>{tex('concrete', 0.6)}</visual>")
    return f"<model name='{oid}'><static>true</static><link name='link'>{vis}{''.join(col)}</link></model>"


def sdf_terrain(bdir):
    """Grass everywhere, asphalt roads + lot with dashed centre lines. Visual only (the ground plane collides)."""
    g, a, m, pad = Obj(), Obj(), Obj(), Obj()
    quad_xy(g, -1500, -1500, 1500, 1500, 0, 6.0)
    for x0, y0, x1, y1, w in ROADS:
        hx, hy = (w / 2, 0) if y0 == y1 else (0, w / 2)
        xa, xb, ya, yb = min(x0, x1) - hy, max(x0, x1) + hy, min(y0, y1) - hx, max(y0, y1) + hx
        quad_xy(a, xa, ya, xb, yb, 0.02, 8.0)
        n = int(math.hypot(x1 - x0, y1 - y0) // 8)  # 3 m dashes every 8 m
        for k in range(n):
            t = (k * 8 + 2.5) * (1 if x1 > x0 or y1 > y0 else -1)
            cx, cy = (x0 + t, y0) if y0 == y1 else (x0, y0 + t)
            if y0 == y1:
                quad_xy(m, cx, cy - 0.12, cx + 3, cy + 0.12, 0.035, 4.0)
            else:
                quad_xy(m, cx - 0.12, cy, cx + 0.12, cy + 3, 0.035, 4.0)
    quad_xy(pad, LOT[0], LOT[1], LOT[2], LOT[3], 0.02, 6.0)
    for o, n in ((g, "ground"), (a, "asphalt"), (m, "markings"), (pad, "pad")):
        o.save(os.path.join(bdir, f"{n}.obj"))
    white = "<material><ambient>0.9 0.9 0.9 1</ambient><diffuse>0.9 0.9 0.9 1</diffuse><specular>0.05 0.05 0.05 1</specular></material>"
    return (mesh_model("ground_visual", os.path.join(bdir, "ground.obj"), tex("grass"))
            + mesh_model("roads", os.path.join(bdir, "asphalt.obj"), tex("asphalt"))
            + mesh_model("staging_pad", os.path.join(bdir, "pad.obj"), tex("concrete", 0.55))
            + mesh_model("road_markings", os.path.join(bdir, "markings.obj"), white))


# ---------------------------------------------------------------- robots (physics unchanged, new looks)

def odom(name):
    return ("<plugin filename='ignition-gazebo-odometry-publisher-system' name='ignition::gazebo::systems::OdometryPublisher'>"
            f"<odom_topic>/model/{name}/odometry</odom_topic><odom_frame>world</odom_frame><dimensions>3</dimensions>"
            "<odom_publish_frequency>30</odom_publish_frequency></plugin>")


def wheel(name, x, y, r, w, vis=""):
    return (f"<link name='{name}'><pose>{x} {y} {r} -1.5708 0 0</pose>{inertial(0.5, 0.003, 0.003, 0.005)}"
            f"<collision name='c'><geometry><cylinder><radius>{r}</radius><length>{w}</length></cylinder></geometry>"
            "<surface><friction><ode><mu>1.0</mu><mu2>1.0</mu2></ode></friction></surface></collision>"
            f"{vis}</link>"
            f"<joint name='{name}_joint' type='revolute'><parent>chassis</parent><child>{name}</child>"
            "<axis><xyz>0 0 1</xyz><limit><lower>-1e16</lower><upper>1e16</upper></limit></axis></joint>")


def caster(name, x, r):
    return (f"<link name='{name}'><pose>{x} 0 {r} 0 0 0</pose>{inertial(0.2, 0.001, 0.001, 0.001)}"
            f"<collision name='c'><geometry><sphere><radius>{r}</radius></sphere></geometry>"
            "<surface><friction><ode><mu>0</mu><mu2>0</mu2></ode></friction></surface></collision></link>"
            f"<joint name='{name}_joint' type='ball'><parent>chassis</parent><child>{name}</child></joint>")


def diff_drive(name, left, right, sep, radius, vmax, wmax):
    lj = "".join(f"<left_joint>{j}_joint</left_joint>" for j in left)
    rj = "".join(f"<right_joint>{j}_joint</right_joint>" for j in right)
    return ("<plugin filename='ignition-gazebo-diff-drive-system' name='ignition::gazebo::systems::DiffDrive'>"
            f"{lj}{rj}<wheel_separation>{sep}</wheel_separation><wheel_radius>{radius}</wheel_radius>"
            f"<topic>/model/{name}/cmd_vel</topic><odom_topic>/model/{name}/wheel_odom</odom_topic>"
            f"<max_linear_velocity>{vmax}</max_linear_velocity><max_angular_velocity>{wmax}</max_angular_velocity>"
            "<max_linear_acceleration>3</max_linear_acceleration><max_angular_acceleration>4</max_angular_acceleration></plugin>")


def ugv(name, x, y, yaw):
    """Clearpath Husky A200 meshes (CC0) on the old 0.9 x 0.55 m box + four 0.15 m wheels. Body mesh is
    stretched ~16% so its wheel arches sit on our wheel positions."""
    r = 0.15
    sx, sy, dz = 1.17, 1.16, -0.152
    parts = [("base", "base_link.stl", (0, 0), 0, (0.08, 0.08, 0.08)), ("top", "top_plate.stl", (0, 0), 0, (0.95, 0.75, 0.05)),
             ("fbump", "bumper.stl", (0.47, 0), 0, (0.08, 0.08, 0.08)), ("rbump", "bumper.stl", (-0.47, 0), 3.141, (0.08, 0.08, 0.08)),
             ("rail", "user_rail.stl", (0.272, 0), 0, (0.45, 0.45, 0.45))]
    vis = "".join(f"<visual name='{n}'><pose>{px * sx:.3f} {py * sy:.3f} {dz} 0 0 {ry}</pose>{mesh('husky/meshes/' + f, (sx, sy, 1.0))}{material(*c)}</visual>"
                  for n, f, (px, py), ry, c in parts)
    body = (f"<link name='chassis'><pose>0 0 {r + 0.12} 0 0 0</pose>{box_inertia(20, 0.9, 0.55, 0.25)}"
            "<collision name='c'><geometry><box><size>0.9 0.55 0.25</size></box></geometry></collision>"
            f"{vis}</link>")
    wv = f"<visual name='v'><pose>0 0 0 1.5708 0 0</pose>{mesh('husky/meshes/wheel.stl', (0.91,) * 3)}{material(0.06, 0.06, 0.06)}</visual>"
    wheels = "".join(wheel(n, wx, wy, r, 0.1, wv) for n, wx, wy in
                     [("fl", 0.3, 0.33), ("fr", 0.3, -0.33), ("rl", -0.3, 0.33), ("rr", -0.3, -0.33)])
    return (f"<model name='{name}'><pose>{x:.2f} {y:.2f} 0 0 0 {yaw:.4f}</pose>{body}{wheels}"
            f"{diff_drive(name, ['fl', 'rl'], ['fr', 'rr'], 0.66, r, 2.0, 1.5)}{odom(name)}</model>")


def quadruped(name, x, y, yaw):
    """ANYmal B mesh (CC-BY 4.0, static legs) on the old hidden wheels + casters: slides, does not walk."""
    r, h = 0.08, 0.45
    pbr = (f"<material><diffuse>1 1 1 1</diffuse><pbr><metal><albedo_map>{MODELS}/anymal_b/materials/textures/Anymal_Albedo.jpg</albedo_map>"
           f"<roughness_map>{MODELS}/anymal_b/materials/textures/Anymal_Roughness.jpg</roughness_map>"
           f"<metalness_map>{MODELS}/anymal_b/materials/textures/Anymal_Metalness.jpg</metalness_map></metal></pbr></material>")
    body = (f"<link name='chassis'><pose>0 0 {h} 0 0 0</pose>{box_inertia(12, 0.7, 0.3, 0.18)}"
            "<collision name='c'><geometry><box><size>0.7 0.3 0.18</size></box></geometry></collision>"
            f"<visual name='anymal'><pose>0 0 {ANYMAL_DZ} 0 0 0</pose>{mesh('anymal_b/meshes/anymal.dae', (ANYMAL_S,) * 3)}{pbr}</visual></link>")
    parts = wheel("wl", 0, 0.2, r, 0.05) + wheel("wr", 0, -0.2, r, 0.05) + caster("cf", 0.28, r) + caster("cb", -0.28, r)
    return (f"<model name='{name}'><pose>{x:.2f} {y:.2f} 0 0 0 {yaw:.4f}</pose>{body}{parts}"
            f"{diff_drive(name, ['wl'], ['wr'], 0.4, r, 1.0, 1.0)}{odom(name)}</model>")


ANYMAL_S, ANYMAL_DZ = 2.6, -0.45  # Fuel mesh is under-scaled; its origin is at foot level, chassis sits 0.45 m up

# Quadcopter: X3 demo parameters; Fuel X3 UAV body + propeller meshes (CC-BY 4.0). The motor model spins the rotor links.
ROTORS = [(0.13, -0.22, "ccw", 1), (-0.13, 0.20, "ccw", 1), (0.13, 0.22, "cw", -1), (-0.13, -0.20, "cw", -1)]


def uav(name, x, y, yaw):
    links, motors, cfg = [], [], []
    for i, (rx, ry, turn, d) in enumerate(ROTORS):
        prop_mesh = f"x3_uav/meshes/propeller_{turn}.dae"
        links.append(f"<link name='rotor_{i}'><pose>{rx} {ry} {UAV_REST_Z + 0.023} 0 0 0</pose>{inertial(0.005, 9.75e-07, 4.17041e-05, 4.26041e-05)}"
                     f"<visual name='v'>{mesh(prop_mesh, (0.1, 0.1, 0.1))}{material(0.08, 0.08, 0.08)}</visual></link>"
                     f"<joint name='rotor_{i}_joint' type='revolute'><parent>base_link</parent><child>rotor_{i}</child>"
                     "<axis><xyz>0 0 1</xyz><limit><lower>-1e16</lower><upper>1e16</upper></limit></axis></joint>")
        motors.append("<plugin filename='ignition-gazebo-multicopter-motor-model-system' name='ignition::gazebo::systems::MulticopterMotorModel'>"
                      f"<robotNamespace>{name}</robotNamespace><jointName>rotor_{i}_joint</jointName><linkName>rotor_{i}</linkName>"
                      f"<turningDirection>{turn}</turningDirection><timeConstantUp>0.0125</timeConstantUp><timeConstantDown>0.025</timeConstantDown>"
                      "<maxRotVelocity>800.0</maxRotVelocity><motorConstant>8.54858e-06</motorConstant><momentConstant>0.016</momentConstant>"
                      f"<commandSubTopic>gazebo/command/motor_speed</commandSubTopic><motorNumber>{i}</motorNumber>"
                      "<rotorDragCoefficient>8.06428e-05</rotorDragCoefficient><rollingMomentCoefficient>1e-06</rollingMomentCoefficient>"
                      f"<motorSpeedPubTopic>motor_speed/{i}</motorSpeedPubTopic><rotorVelocitySlowdownSim>10</rotorVelocitySlowdownSim>"
                      "<motorType>velocity</motorType></plugin>")
        cfg.append(f"<rotor><jointName>rotor_{i}_joint</jointName><forceConstant>8.54858e-06</forceConstant>"
                   f"<momentConstant>0.016</momentConstant><direction>{d}</direction></rotor>")
    base = (f"<link name='base_link'><pose>0 0 {UAV_REST_Z} 0 0 0</pose>{inertial(1.5, 0.0347563, 0.07, 0.0977)}"
            "<collision name='c'><geometry><box><size>0.47 0.47 0.11</size></box></geometry></collision>"
            f"<visual name='v'>{mesh('x3_uav/meshes/x3.dae')}</visual>"
            "</link>")
    ctl = ("<plugin filename='ignition-gazebo-multicopter-control-system' name='ignition::gazebo::systems::MulticopterVelocityControl'>"
           f"<robotNamespace>{name}</robotNamespace><commandSubTopic>gazebo/command/twist</commandSubTopic><enableSubTopic>enable</enableSubTopic>"
           "<comLinkName>base_link</comLinkName><velocityGain>2.7 2.7 2.7</velocityGain><attitudeGain>2 3 0.15</attitudeGain>"
           "<angularRateGain>0.4 0.52 0.18</angularRateGain><maximumLinearAcceleration>2 2 2</maximumLinearAcceleration>"
           f"<rotorConfiguration>{''.join(cfg)}</rotorConfiguration></plugin>")
    return (f"<model name='{name}'><pose>{x:.2f} {y:.2f} 0 0 0 {yaw:.4f}</pose>{base}"
            f"{''.join(links)}"
            f"{''.join(motors)}{ctl}{odom(name)}</model>")


BUILDERS = {"uav": uav, "ugv": ugv, "quadruped": quadruped}


def generate(fleet, mesh_dir):
    home = (fleet["home_lat"], fleet["home_lng"])
    parts, footprints = [], []
    for i, o in enumerate(fleet.get("obstacles", [])):
        pts = [to_enu(home, lat, lon) for lat, lon in o["polygon"]]
        if len(pts) >= 3:
            footprints.append(pts)
            parts.append(sdf_building(o["id"], pts, i, mesh_dir))
    victims = [to_enu(home, t["lat"], t["lon"]) for t in fleet.get("targets", [])]
    for i, (t, v) in enumerate(zip(fleet.get("targets", []), victims)):
        parts.append(sdf_victim(t["id"], i, *v))
    for r in fleet["robots"]:
        if r.get("gazebo") and r["vehicle_type"] in BUILDERS:
            parts.append(BUILDERS[r["vehicle_type"]](model_name(r["robot_id"]), *robot_pose(r)))
    parts += scenery(footprints, victims)
    return f"""<?xml version="1.0"?>
<!-- GENERATED by sim/gazebo/gen_world.py from sim-fleet.json; do not edit. -->
<sdf version="1.8">
<world name="team">
<physics name="4ms" type="ignored"><max_step_size>0.004</max_step_size><real_time_factor>1.0</real_time_factor></physics>
<plugin filename="ignition-gazebo-physics-system" name="ignition::gazebo::systems::Physics"/>
<plugin filename="ignition-gazebo-user-commands-system" name="ignition::gazebo::systems::UserCommands"/>
<plugin filename="ignition-gazebo-scene-broadcaster-system" name="ignition::gazebo::systems::SceneBroadcaster"/>
<scene><ambient>0.6 0.6 0.65 1</ambient><background>0.55 0.72 0.92 1</background><grid>false</grid><shadows>true</shadows>
<sky><clouds><speed>3</speed></clouds></sky></scene>
<light type="directional" name="sun"><cast_shadows>true</cast_shadows><pose>0 0 200 0 0 0</pose>
<diffuse>1 0.96 0.88 1</diffuse><specular>0.5 0.5 0.5 1</specular><direction>-0.5 0.35 -0.75</direction></light>
<model name="ground_plane"><static>true</static><link name="link">
<collision name="c"><geometry><plane><normal>0 0 1</normal><size>3000 3000</size></plane></geometry></collision>
</link></model>
{sdf_terrain(mesh_dir)}
{chr(10).join(parts)}
</world>
</sdf>
"""



def main():
    root = os.path.dirname(os.path.dirname(HERE))
    ap = argparse.ArgumentParser()
    ap.add_argument("--fleet", default=os.path.join(root, "deploy/seed/sim-fleet.json"))
    ap.add_argument("--out", default=os.path.join(root, "sim/gazebo/build/team.sdf"))
    a = ap.parse_args()
    with open(a.fleet) as f:
        fleet = json.load(f)
    if not any(r.get("gazebo") for r in fleet["robots"]):
        sys.exit(f"{a.fleet}: no robot has \"gazebo\": true")
    if not os.path.isdir(os.path.join(MODELS, "x3_uav")):
        sys.exit(f"{MODELS}: missing assets, run sim/gazebo/fetch_assets.sh")
    out = os.path.abspath(a.out)
    os.makedirs(os.path.dirname(out), exist_ok=True)
    with open(out, "w") as f:
        f.write(generate(fleet, os.path.join(os.path.dirname(out), MESH_DIR)))
    print(out)


if __name__ == "__main__":
    main()
