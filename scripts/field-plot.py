#!/usr/bin/env python3
"""Plots for one field-data run folder (made by scripts/field-collect.sh).

  python3 scripts/field-plot.py /home/ansl/hoang_nam_workplace/field-data/<run>

Writes <run>/plots/*.png and <run>/plots/index.html. Uses whatever exists in the folder:
gcs/*.csv (telemetry, events, audit), <robot>/journal-*.log (CA bridge, nav) and
<robot>/bag (ROS 2 bag: /Odometry, read with the optional 'rosbags' package).
One measure per chart (no dual axes); robots keep a fixed colour in every chart.
"""
import csv, html, json, math, re, sys
from datetime import datetime, timezone
from pathlib import Path

import matplotlib
matplotlib.use("Agg")
import matplotlib.dates as mdates
import matplotlib.pyplot as plt

ROBOT_COLORS = {"ugv-201": "#257de0", "ugv-202": "#f47230"}          # validated pair (dataviz palette slots 1-2)
CAT = ["#00b894", "#f2a600", "#ee7fac", "#6a4ce2", "#008a17", "#ec4647", "#257de0", "#f47230"]
TEXT, MUTED, GRID = "#191919", "#666666", "#e6e6e6"
plt.rcParams.update({
    "figure.dpi": 110, "savefig.dpi": 140, "font.size": 10, "axes.edgecolor": MUTED,
    "axes.labelcolor": TEXT, "xtick.color": MUTED, "ytick.color": MUTED, "axes.grid": True,
    "grid.color": GRID, "grid.linewidth": 0.8, "axes.spines.top": False, "axes.spines.right": False,
    "lines.linewidth": 2, "legend.frameon": False,
})


def color(robot, i=0):
    return ROBOT_COLORS.get(robot, CAT[i % len(CAT)])


def ts(s):
    s = s.strip()
    if not s:
        return None
    s = re.sub(r"(\.\d{6})\d+", r"\1", s)
    for f in ("%Y-%m-%d %H:%M:%S.%f%z", "%Y-%m-%d %H:%M:%S%z"):
        try:
            return datetime.strptime(s.replace("+00", "+0000") if s.endswith("+00") else s, f)
        except ValueError:
            pass
    return None


def read_csv(p):
    if not p.exists():
        return []
    with open(p, newline="") as f:
        return list(csv.DictReader(f))


def num(v):
    try:
        x = float(v)
        return x if math.isfinite(x) else None
    except (TypeError, ValueError):
        return None


class Out:
    def __init__(self, run):
        self.dir = run / "plots"
        self.dir.mkdir(exist_ok=True)
        self.items = []

    def save(self, fig, name, title, note=""):
        fig.suptitle(title, x=0.01, ha="left", fontsize=13, color=TEXT)
        fig.tight_layout()
        fig.savefig(self.dir / f"{name}.png", bbox_inches="tight")
        plt.close(fig)
        self.items.append((name, title, note))

    def index(self, run):
        rows = "\n".join(
            f'<section><h2>{html.escape(t)}</h2><p>{html.escape(n)}</p><img src="{n_}.png" alt="{html.escape(t)}"></section>'
            for n_, t, n in self.items)
        (self.dir / "index.html").write_text(f"""<!doctype html><meta charset="utf-8"><title>{html.escape(run.name)}</title>
<style>body{{font:15px system-ui,sans-serif;margin:24px;color:#191919;background:#fff;max-width:1200px}}
img{{max-width:100%;border:1px solid #e6e6e6}}h2{{margin:28px 0 4px;font-size:18px}}p{{color:#666;margin:0 0 8px}}</style>
<h1>Field run {html.escape(run.name)}</h1>{rows}""")


def timefmt(ax):
    loc = mdates.AutoDateLocator(minticks=5, maxticks=10)
    ax.xaxis.set_major_locator(loc)
    ax.xaxis.set_major_formatter(mdates.ConciseDateFormatter(loc, show_offset=False))
    ax.set_xlabel("time (UTC)")


def legend_below(ax, **kw):
    ax.legend(loc="upper center", bbox_to_anchor=(0.5, -0.28), ncol=kw.pop("ncol", 4), **kw)


def by_robot(rows, key="robot_id"):
    out = {}
    for r in rows:
        out.setdefault(r.get(key) or "-", []).append(r)
    return dict(sorted(out.items()))


# ---------------------------------------------------------------- GCS telemetry
def telemetry_plots(run, out):
    rows = read_csv(run / "gcs" / "telemetry.csv")
    if not rows:
        return
    robots = by_robot(rows)
    for r in rows:
        r["t"] = ts(r["time"])

    # 1. trajectory (GPS, local metres around the first valid fix)
    pts = [(num(r["latitude_deg"]), num(r["longitude_deg"])) for r in rows if r.get("position_valid") == "t"]
    pts = [p for p in pts if p[0] and p[1]]
    if pts:
        lat0, lon0 = pts[0]
        k = 111_320.0
        allxy = []
        for rs in robots.values():
            allxy += [((num(r["longitude_deg"]) - lon0) * k * math.cos(math.radians(lat0)), (num(r["latitude_deg"]) - lat0) * k)
                      for r in rs if r.get("position_valid") == "t" and num(r["latitude_deg"])]
        wx = max(p[0] for p in allxy) - min(p[0] for p in allxy) or 1
        wy = max(p[1] for p in allxy) - min(p[1] for p in allxy) or 1
        fw = 10.0
        fig, ax = plt.subplots(figsize=(fw, max(3.0, min(10.0, fw * wy / wx + 1.2))))
        for i, (rid, rs) in enumerate(robots.items()):
            xy = [((num(r["longitude_deg"]) - lon0) * k * math.cos(math.radians(lat0)), (num(r["latitude_deg"]) - lat0) * k)
                  for r in rs if r.get("position_valid") == "t" and num(r["latitude_deg"])]
            if not xy:
                continue
            ax.plot(*zip(*xy), color=color(rid, i), label=rid)
            ax.plot(*xy[0], "o", ms=8, color=color(rid, i), mec="white", mew=2)
            ax.plot(*xy[-1], "s", ms=8, color=color(rid, i), mec="white", mew=2)
            ax.annotate(rid, xy[-1], xytext=(6, 6), textcoords="offset points", color=TEXT)
        ax.set_aspect("equal")
        ax.set_xlabel("east (m)"); ax.set_ylabel("north (m)")
        ax.legend(title="● start  ■ end", loc="center left", bbox_to_anchor=(1.01, 0.5))
        out.save(fig, "01-gps-trajectory", "GPS trajectory", "Positions from PX4 (only samples with a valid fix), metres from the first fix.")

    def series(field, name, title, ylabel, note, ylim0=True):
        fig, ax = plt.subplots(figsize=(11, 3.6))
        any_ = False
        for i, (rid, rs) in enumerate(robots.items()):
            d = [(r["t"], num(r[field])) for r in rs if r["t"] and num(r[field]) is not None]
            if d:
                any_ = True
                ax.plot(*zip(*d), color=color(rid, i), label=rid)
        if not any_:
            plt.close(fig); return
        if ylim0:
            ax.set_ylim(bottom=0)
        ax.set_ylabel(ylabel); timefmt(ax); legend_below(ax)
        out.save(fig, name, title, note)

    series("ground_speed_mps", "02-speed", "Ground speed", "m/s", "PX4 ground speed (about 1 sample per second).")
    series("battery_percent", "03-battery", "Battery", "%", "Pixhawk/LiDAR 3S pack (the NUC battery is not measured).")

    # 4. mode + armed timeline
    modes = sorted({r["mode"] for r in rows if r.get("mode")})
    mcol = {m: CAT[i % len(CAT)] for i, m in enumerate(modes)}
    fig, ax = plt.subplots(figsize=(11, 1.2 + 0.9 * len(robots)))
    for y, (rid, rs) in enumerate(robots.items()):
        rs = [r for r in rs if r["t"]]
        for a, b in zip(rs, rs[1:] + [None]):
            end = b["t"] if b else a["t"]
            w = (end - a["t"]).total_seconds() / 86400
            ax.broken_barh([(mdates.date2num(a["t"]), max(w, 1e-6))], (y - 0.35, 0.5), color=mcol.get(a["mode"], MUTED))
            if a.get("armed") == "t":
                ax.broken_barh([(mdates.date2num(a["t"]), max(w, 1e-6))], (y + 0.2, 0.12), color=TEXT)
    ax.set_yticks(range(len(robots)), list(robots))
    ax.grid(axis="y", visible=False); timefmt(ax)
    handles = [plt.Rectangle((0, 0), 1, 1, color=mcol[m]) for m in modes] + [plt.Rectangle((0, 0), 1, 1, color=TEXT)]
    ax.legend(handles, modes + ["armed"], ncol=min(len(modes) + 1, 7), loc="upper center", bbox_to_anchor=(0.5, -0.45))
    out.save(fig, "04-mode-armed", "PX4 mode and arming", "Coloured bar = PX4 mode; thin dark bar above = armed.")

    # 5. distance between the two robots (follow / formation gap)
    if len(robots) == 2:
        (a, ra), (b, rb) = robots.items()
        idx = {r["t"].replace(microsecond=0): r for r in rb if r["t"] and r.get("position_valid") == "t"}
        d = []
        for r in ra:
            if not r["t"] or r.get("position_valid") != "t":
                continue
            o = idx.get(r["t"].replace(microsecond=0))
            if not o:
                continue
            la, lo = num(r["latitude_deg"]), num(r["longitude_deg"])
            lb, lob = num(o["latitude_deg"]), num(o["longitude_deg"])
            dx = (lob - lo) * 111_320 * math.cos(math.radians(la)); dy = (lb - la) * 111_320
            d.append((r["t"], math.hypot(dx, dy)))
        if d:
            fig, ax = plt.subplots(figsize=(11, 3.4))
            ax.plot(*zip(*d), color=CAT[3], label=f"{a} ↔ {b}")
            ax.axhline(2, color="#ec4647", lw=1, ls="--", label="2 m: follower pauses")
            ax.axhline(1, color="#ec4647", lw=1, ls=":", label="1 m: follower STOP")
            ax.set_ylim(bottom=0); ax.set_ylabel("m"); timefmt(ax); legend_below(ax)
            out.save(fig, "05-robot-distance", "Distance between the robots", "GPS distance, matched per second (follow / swarm separation).")


# ---------------------------------------------------------------- events and commands
def event_plots(run, out):
    ev = read_csv(run / "gcs" / "robot_events.csv")
    au = [r for r in read_csv(run / "gcs" / "audit.csv") if r.get("action", "").startswith("control.command.")]
    if not ev and not au:
        return
    fig, axes = plt.subplots(2, 1, figsize=(11, 6.5), sharex=True)
    for ax, rows, key, tkey, title in ((axes[0], ev, "code", "received_at", "robot events"),
                                      (axes[1], au, "action", "time", "commands sent")):
        labels = sorted({(r[key] or "").replace("control.command.COMMAND_KIND_", "") for r in rows})
        y = {l: i for i, l in enumerate(labels)}
        for i, (rid, rs) in enumerate(by_robot(rows).items()):
            xs = [ts(r[tkey]) for r in rs]
            ys = [y[(r[key] or "").replace("control.command.COMMAND_KIND_", "")] for r in rs]
            ok = [(x, yy, r) for x, yy, r in zip(xs, ys, rs) if x]
            if not ok:
                continue
            fail = [(x, yy) for x, yy, r in ok if "FAILED" in (r.get("details") or "") or "REJECT" in (r.get("details") or "").replace("REJECT_REASON_UNSPECIFIED", "")]
            ax.scatter([o[0] for o in ok], [o[1] for o in ok], s=36, color=color(rid, i), label=rid, edgecolors="white", linewidths=1.5, zorder=3)
            if fail:
                ax.scatter(*zip(*fail), s=110, facecolors="none", edgecolors="#ec4647", linewidths=1.5, zorder=4,
                           label=f"{rid} failed" if i == 0 else None)
        ax.set_yticks(range(len(labels)), labels, fontsize=8)
        ax.set_title(title, loc="left", color=TEXT); ax.legend(loc="center left", bbox_to_anchor=(1.01, 0.5), fontsize=8)
    timefmt(axes[1])
    out.save(fig, "06-events-commands", "Robot events and operator commands", "Red ring = command failed or rejected.")


# ---------------------------------------------------------------- journals: CA bridge and nav
LINE_TS = re.compile(r"^(\w{3} \d+ \d\d:\d\d:\d\d)")
CA = re.compile(r"\[(\d+\.\d+)\] \[serial_ca_bridge\]: TX seq=\d+ status=([A-Z_]+) heading=([+-]?[\d.]+)rad speed=([\d.]+)m/s clearance=([\d.]+)m")
NAV = re.compile(r"\[(\d+\.\d+)\] \[orgcs_nav\]: state=(\w+)")


def journal_plots(run, out):
    ca, nav = {}, {}
    for rdir in sorted(p for p in run.iterdir() if p.is_dir() and p.name.startswith("ugv-")):
        f = rdir / "journal-ca-serial-bridge.log"
        if f.exists():
            for m in CA.finditer(f.read_text(errors="replace")):
                ca.setdefault(rdir.name, []).append((datetime.fromtimestamp(float(m[1]), timezone.utc), m[2], float(m[4]), float(m[5])))
        f = rdir / "journal-orgcs-nav.log"
        if f.exists():
            for m in NAV.finditer(f.read_text(errors="replace")):
                nav.setdefault(rdir.name, []).append((datetime.fromtimestamp(float(m[1]), timezone.utc), m[2]))
    if ca:
        for field, name, title, ylabel, note in ((3, "07-ca-clearance", "CA clearance", "m", "Distance to the nearest obstacle seen by the LiDAR collision avoidance (CA)."),
                                                 (2, "08-ca-speed", "CA allowed speed", "m/s", "Speed the CA lets the firmware use (0 = blocked).")):
            fig, ax = plt.subplots(figsize=(11, 3.4))
            for i, (rid, rs) in enumerate(ca.items()):
                ax.plot([r[0] for r in rs], [r[field] for r in rs], color=color(rid, i), label=rid, lw=1.5)
            ax.set_ylim(bottom=0); ax.set_ylabel(ylabel); timefmt(ax); legend_below(ax)
            out.save(fig, name, title, note)
        timeline(out, ca, 1, "09-ca-status", "CA status", "FORWARD / AVOID_LEFT / AVOID_RIGHT / BLOCKED / INVALID over time (INVALID or BLOCKED = no motion in AUTO).")
    if nav:
        timeline(out, nav, 1, "10-nav-state", "Onboard navigation state", "orgcs_nav state on each robot (idle, planning, driving, recovering, ...).")


def timeline(out, data, k, name, title, note):
    cats = sorted({r[k] for rs in data.values() for r in rs})
    cc = {c: CAT[i % len(CAT)] for i, c in enumerate(cats)}
    fig, ax = plt.subplots(figsize=(11, 1.2 + 0.9 * len(data)))
    for y, (rid, rs) in enumerate(sorted(data.items())):
        for a, b in zip(rs, rs[1:] + [None]):
            end = b[0] if b else a[0]
            ax.broken_barh([(mdates.date2num(a[0]), max((end - a[0]).total_seconds() / 86400, 1e-6))], (y - 0.35, 0.7), color=cc[a[k]])
    ax.set_yticks(range(len(data)), sorted(data)); ax.grid(axis="y", visible=False); timefmt(ax)
    ax.legend([plt.Rectangle((0, 0), 1, 1, color=cc[c]) for c in cats], cats, ncol=min(len(cats), 6), loc="upper center", bbox_to_anchor=(0.5, -0.45))
    out.save(fig, name, title, note)


# ---------------------------------------------------------------- ROS bags: SLAM odometry
def bag_plots(run, out):
    bags = {p.parent.name: p for p in run.glob("ugv-*/bag") if p.is_dir()}
    if not bags:
        return
    try:
        from rosbags.highlevel import AnyReader
    except ImportError:
        print("bag plots skipped: pip install rosbags", file=sys.stderr)
        return
    paths = {}
    for rid, p in bags.items():
        try:
            with AnyReader([p]) as r:
                conns = [c for c in r.connections if c.topic == "/Odometry"]
                xy = []
                for c, t, raw in r.messages(connections=conns):
                    m = r.deserialize(raw, c.msgtype)
                    xy.append((m.pose.pose.position.x, m.pose.pose.position.y))
                if xy:
                    paths[rid] = xy
        except Exception as e:  # a bag cut by power loss: plot what can be read
            print(f"{rid}: bag read failed: {e}", file=sys.stderr)
    if not paths:
        return
    fig, axes = plt.subplots(1, len(paths), figsize=(6 * len(paths), 6), squeeze=False)
    for ax, (i, (rid, xy)) in zip(axes[0], enumerate(sorted(paths.items()))):
        ax.plot(*zip(*xy), color=color(rid, i), lw=1.5)
        ax.plot(*xy[0], "o", ms=8, color=color(rid, i), mec="white", mew=2)
        ax.plot(*xy[-1], "s", ms=8, color=color(rid, i), mec="white", mew=2)
        ax.set_aspect("equal"); ax.set_title(f"{rid} (own SLAM frame)", loc="left", color=TEXT)
        ax.set_xlabel("x (m)"); ax.set_ylabel("y (m)")
    out.save(fig, "11-slam-odometry", "SLAM trajectory (FAST-LIO /Odometry)", "Each robot in its own SLAM frame (● start, ■ end).")


def main():
    run = Path(sys.argv[1]).resolve()
    out = Out(run)
    for f in (telemetry_plots, event_plots, journal_plots, bag_plots):
        try:
            f(run, out)
        except Exception as e:
            print(f"{f.__name__} failed: {e!r}", file=sys.stderr)
    out.index(run)
    runs = sorted((d for d in run.parent.iterdir() if (d / "plots" / "index.html").exists()), reverse=True)
    links = "\n".join(f'<li><a href="{html.escape(d.name)}/plots/index.html">{html.escape(d.name)}</a> '
                      f'({len(list((d / "plots").glob("*.png")))} plots)</li>' for d in runs)
    (run.parent / "index.html").write_text(f"""<!doctype html><meta charset="utf-8"><title>Field data</title>
<style>body{{font:15px system-ui,sans-serif;margin:24px;color:#191919;background:#fff}}li{{margin:6px 0}}</style>
<h1>Field data</h1><ul>{links}</ul>""")
    print(f"{len(out.items)} plots -> {out.dir}/index.html")


if __name__ == "__main__":
    main()
