#!/usr/bin/env python3
"""Generate a conservative QGC baseline and an audit from two parameter dumps."""
import argparse
from collections import Counter
from decimal import Decimal, InvalidOperation
import hashlib
from pathlib import Path
import re
import tempfile


# First matching rule owns the count. Keep the full policy in the generated audit.
GROUPS = [
    (r"CAL_.*", "CAL_*", "Sensor IDs, offsets, scales, priorities and mounting rotations. Calibrate this hardware."),
    (r".*_(ID|PRIO|ROT)", "*_ID / *_PRIO / *_ROT", "Identity, device selection and mounting. Exclude all such suffixes conservatively, including MAV_SYS_ID."),
    (r"SENS_BOARD_.*", "SENS_BOARD_*", "Board orientation and level offsets depend on installation."),
    (r"PWM_.*", "PWM_* (including PWM_MAIN_*)", "Actuator wiring, function, reversal, limits, neutral/failsafe and rates must be checked on this vehicle."),
    (r"RC.*", "RC* (including RC_MAP_*)", "Receiver channels, endpoints, trim, reversal, switches and protocol depend on the radio."),
    (r"COM_FLTMODE[1-6]", "COM_FLTMODE1..6", "Native PX4 flight-mode switch slots depend on the receiver and operator setup."),
    (r"BAT.*", "BAT*", "Exclude the entire battery group, including BAT*_V_*, current calibration, cell counts and thresholds. Configure and verify the actual pack/power module."),
    (r"TC_.*", "TC_*", "Thermal calibration and its enable flags belong to the installed sensors."),
    (r"LND_.*", "LND_*", "Exclude all LND_ fields, including LND_FLIGHT_T_HI/LO accumulated usage. LNDMC_* is retained when equal; it is a navigation limit, not a usage counter."),
    (r"COM_(FLIGHT_UUID|POWER_COUNT)", "COM_FLIGHT_UUID / COM_POWER_COUNT", "Flight and power-cycle counters are local history, not settings to clone."),
    (r"SYS_(CAL_.*|FAC_CAL_MODE)", "SYS_CAL_* / SYS_FAC_CAL_MODE", "Calibration procedures and factory-calibration state belong to this board."),
    (r"SENS_DPRES_OFF", "SENS_DPRES_OFF", "Differential-pressure zero is a sensor calibration."),
    (r"EKF2_MAG_DECL", "EKF2_MAG_DECL", "Geographic magnetic declination is learned/site-dependent. The small difference is not a gain to copy."),
    (r"EKF2_.*_POS_[XYZ]|GPS_(PITCH|YAW)_OFFSET", "EKF2_*_POS_[XYZ] / GPS_*_OFFSET", "Sensor lever arms and antenna orientation depend on mounting."),
    (r"UAVCAN_(EC|SV)_.*", "UAVCAN_EC_* / UAVCAN_SV_*", "CAN actuator mapping, direction and limits also belong to the vehicle."),
]


def exclusion(name):
    return next((label for pattern, label, _ in GROUPS if re.fullmatch(pattern, name)), None)


def parse(text):
    params = {}
    target = None
    for number, line in enumerate(text.splitlines(), 1):
        line = line.strip()
        if not line or line.startswith('#'):
            continue
        fields = line.split()
        if len(fields) != 5:
            raise ValueError(f"line {number}: expected system component name value type")
        system, component, name, raw, kind = fields
        if not re.fullmatch(r"[A-Z][A-Z0-9_]*", name):
            raise ValueError(f"line {number}: invalid parameter name")
        try:
            address = int(system), int(component)
            param_type = int(kind)
            value = Decimal(raw)
        except (ValueError, InvalidOperation) as exc:
            raise ValueError(f"line {number}: invalid number") from exc
        if not (1 <= address[0] <= 255 and 0 <= address[1] <= 255 and 1 <= param_type <= 10):
            raise ValueError(f"line {number}: invalid target or MAV_PARAM_TYPE")
        if not value.is_finite() or (param_type <= 8 and value != value.to_integral_value()):
            raise ValueError(f"line {number}: nonfinite or nonintegral value")
        if target is not None and target != address:
            raise ValueError("multiple targets in one dump are not supported")
        target = address
        if name in params:
            raise ValueError(f"line {number}: duplicate parameter {name}")
        params[name] = (raw, param_type, value)
    if not params:
        raise ValueError("empty parameter dump")
    return params


def equal(a, b):
    return a is not None and b is not None and a[1:] == b[1:]


def reason(name):
    group = exclusion(name)
    if group:
        return next(description for _, label, description in GROUPS if label == group)
    if name == 'HEADING_D':
        return "Custom Simulink heading-controller derivative gain differs. Tune and bench-check this chassis; do not choose either value automatically."
    return "Not shared by the inputs. Investigate hardware, tuning or runtime state on this vehicle before setting it."


def generate(a_text, b_text, labels):
    a, b = parse(a_text), parse(b_text)
    names = sorted(a.keys() | b.keys())
    common = [n for n in names if equal(a.get(n), b.get(n)) and not exclusion(n)]
    different = [n for n in names if not equal(a.get(n), b.get(n))]
    excluded = Counter(exclusion(n) for n in names if exclusion(n))
    hashes = [hashlib.sha256(t.encode()).hexdigest() for t in (a_text, b_text)]
    output = ["# QGC parameter file: system component name value MAV_PARAM_TYPE",
              "# Target columns are placeholders (1, 1); select the intended PX4 in QGC.",
              "# Read per-vehicle.md before loading. Equal values are not hardware acceptance.",
              "# NAV_AUTO rewrites navigation profile parameters while disarmed; see README.md."]
    output += [f"1\t1\t{n}\t{a[n][0]}\t{a[n][1]}" for n in common]
    report = ["# Per-vehicle parameter audit", "",
              "Generated by `make_common.py`. Do not edit this file by hand.", "",
              f"Inputs: {labels[0]} ({len(a)} params), {labels[1]} ({len(b)} params).",
              f"Common: **{len(common)}**. Differing or missing: **{len(different)}**. "
              f"Excluded by policy: **{sum(excluded.values())}** unique names in **{len(GROUPS)}** rules "
              f"(**{len(excluded)}** matched groups). Differences can also be excluded; counts overlap.", "",
              f"Input SHA-256 ({labels[0]}): `{hashes[0]}`.", "",
              f"Input SHA-256 ({labels[1]}): `{hashes[1]}`.", "",
              "Numeric values are compared exactly with Decimal, with matching MAV_PARAM_TYPE. "
              "Equivalent spellings such as 1 and 1.0 match. The first input's spelling is preserved. "
              "Missing names and type changes are differences. No tolerance hides calibration changes.", "",
              "The output uses QGC target placeholders 1/1, not either vehicle's identity. "
              "Do not load a full donor dump. Calibrate sensors/compasses and level; verify board orientation. "
              "Configure PWM_MAIN_REV, PWM_MAIN_FUNCn, ESC/servo neutral and limits with wheels lifted. "
              "Configure RC only if fitted. Assign MAV_SYS_ID if sharing a MAVLink network.", "",
              "## Every difference", "",
              f"| Parameter | {labels[0]} | {labels[1]} | Why it needs vehicle review |",
              "|---|---|---|---|"]
    for n in different:
        def cell(p):
            return f"`{p[0]}` (type {p[1]})" if p else "missing"
        report.append(f"| `{n}` | {cell(a.get(n))} | {cell(b.get(n))} | {reason(n)} |")
    report += ["", "## Every exclusion rule", "",
               "First matching rule owns the count. Equal excluded values remain excluded. "
               "All other differences are omitted from common.params too.", ""]
    for _, label, description in GROUPS:
        members = [n for n in names if exclusion(n) == label]
        report += [f"### {label} ({len(members)})", "", description, "",
                   ', '.join(f'`{n}`' for n in members) or "No names matched in these inputs.", ""]
    report += ["## Retained navigation and safety policy", "",
               "The eight automatic profile parameters stay in common.params when equal: "
               "EKF2_GPS_CTRL, EKF2_MAG_TYPE, EKF2_HGT_REF, EKF2_EV_CTRL, EKF2_EV_DELAY, "
               "NAV_ACC_RAD, EKF2_NOAID_TOUT and SYS_HAS_GPS. ORGCS_EDGE_NAV_AUTO=true "
               "with EV_MODE=send rewrites these with readback and reboots PX4, only while disarmed. "
               "The captured baseline is the indoor SLAM profile. See the kit README for GPS behavior.", "",
               "Shared custom gains, airframe, arming/failsafe and circuit-breaker values are retained "
               "as evidence of this lab firmware setup. Review them for the same hardware before loading. "
               "They are not generic rover defaults or proof of safe behavior. SYS_AUTOSTART=50005 "
               "requires the custom airframe. Never change checks merely to force acceptance.", ""]
    return '\n'.join(output) + '\n', '\n'.join(report), (len(common), len(different), len(GROUPS), len(excluded))


def self_test():
    a = "# QGC\n1 1 KEEP 1.0 9\n1 1 CAL_ACC0_XOFF 2 9\n1 1 HEADING_D 2 9\n1 1 TYPE 1 6\n1 1 ONLY 2 6\n"
    b = "2 1 KEEP 1e0 9\n2 1 CAL_ACC0_XOFF 2.0 9\n2 1 HEADING_D 0.5 9\n2 1 TYPE 1 9\n"
    common, report, counts = generate(a, b, ('A', 'B'))
    assert set(parse(common)) == {'KEEP'} and counts[:2] == (1, 3)
    assert 'missing' in report and 'HEADING_D' in report and 'type 9' in report
    for name in ('CAL_MAG0_ROT', 'DEVICE_ID', 'DEVICE_PRIO', 'DEVICE_ROT', 'SENS_BOARD_X_OFF',
                 'PWM_MAIN_REV', 'RC1_MAX', 'RC_MAP_ARM_SW', 'MAV_SYS_ID', 'BAT1_V_DIV',
                 'TC_G_ENABLE', 'LND_FLIGHT_T_LO', 'COM_FLIGHT_UUID', 'UAVCAN_SV_FUNC1'):
        assert exclusion(name), name
    for name in ('SYS_HAS_GPS', 'EKF2_EV_DELAY', 'LNDMC_ALT_MAX', 'COM_RCL_EXCEPT'):
        assert not exclusion(name), name
    for bad in ('', '1 1 X nan 9', '1 1 X inf 9', '1 1 X 1.5 6', '1 1 X 1 99',
                '1 1 X 1', '1 1 X 1 6\n1 1 X 2 6', '1 1 X 1 6\n2 1 Y 1 6'):
        try:
            parse(bad)
        except ValueError:
            pass
        else:
            raise AssertionError(bad)
    with tempfile.TemporaryDirectory() as directory:
        path = Path(directory) / 'common.params'
        path.write_text(common)
        assert parse(path.read_text()) == parse(common)
    print('self-test: passed')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('dump_a', nargs='?', type=Path)
    parser.add_argument('dump_b', nargs='?', type=Path)
    parser.add_argument('--label-a', default='first dump')
    parser.add_argument('--label-b', default='second dump')
    parser.add_argument('--output-dir', type=Path, default=Path(__file__).resolve().parent)
    parser.add_argument('--self-test', action='store_true')
    args = parser.parse_args()
    if args.self_test:
        self_test()
    if not args.dump_a and not args.dump_b and args.self_test:
        return
    if not args.dump_a or not args.dump_b:
        parser.error('provide two QGC dumps, or --self-test')
    for label in (args.label_a, args.label_b):
        if not re.fullmatch(r'[A-Za-z0-9 _-]+', label):
            parser.error('labels must contain only letters, digits, spaces, underscores and hyphens')
    try:
        common, report, counts = generate(args.dump_a.read_bytes().decode('utf-8'),
                                          args.dump_b.read_bytes().decode('utf-8'),
                                          (args.label_a, args.label_b))
    except (OSError, ValueError) as exc:
        parser.error(str(exc))
    args.output_dir.mkdir(parents=True, exist_ok=True)
    (args.output_dir / 'common.params').write_text(common)
    (args.output_dir / 'per-vehicle.md').write_text(report)
    print(f'common params: {counts[0]}; differing params: {counts[1]}; '
          f'excluded groups: {counts[2]} ({counts[3]} matched)')


if __name__ == '__main__':
    main()
