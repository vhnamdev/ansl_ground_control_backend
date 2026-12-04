#!/usr/bin/env python3
"""Offline PX4 Ackermann steering diagnostics (pyulog and numpy).

Values are held from the latest sample, with n/a before a topic's first sample.
Instance 0 is used. PX4 yaw is clockwise from north; velocity is north/east.
Summary checks use attitude timestamps (independent of --step).
"""

import argparse
import csv
from datetime import datetime, timezone
import sys

import numpy as np
from pyulog import ULog


def wrap_deg(angle):
    """Wrap degrees to [-180, 180)."""
    return (np.asarray(angle) + 180.0) % 360.0 - 180.0


def correlation(x, y):
    """Pearson correlation, or NaN for insufficient/constant data."""
    x, y = np.asarray(x, dtype=float), np.asarray(y, dtype=float)
    good = np.isfinite(x) & np.isfinite(y)
    x, y = x[good], y[good]
    if len(x) < 3 or np.ptp(x) == 0 or np.ptp(y) == 0:
        return float('nan')
    return float(np.corrcoef(x, y)[0, 1])


class Samples:
    def __init__(self, ulog):
        self.topics = {d.name: d.data for d in ulog.data_list if d.multi_id == 0}

    def get(self, topic, field, times):
        data = self.topics.get(topic, {})
        result = np.full(len(times), np.nan)
        if field not in data or not len(data.get('timestamp', [])):
            return result
        index = np.searchsorted(data['timestamp'], times, side='right') - 1
        good = index >= 0
        result[good] = data[field][index[good]]
        return result

    def calculate(self, times):
        def get(topic, field):
            return self.get(topic, field, times)

        r = {}
        for name, topic, field in (
            ('nav', 'vehicle_status', 'nav_state'),
            ('arm', 'vehicle_status', 'arming_state'),
            ('source', 'manual_control_setpoint', 'data_source'),
            ('rc1', 'input_rc', 'values[0]'),
            ('rc3', 'input_rc', 'values[2]'),
            ('roll', 'manual_control_setpoint', 'roll'),
            ('throttle', 'manual_control_setpoint', 'throttle'),
            ('out1', 'actuator_outputs', 'output[0]'),
            ('out3', 'actuator_outputs', 'output[2]'),
        ):
            r[name] = get(topic, field)
        q = np.array([get('vehicle_attitude', 'q[%d]' % i) for i in range(4)])
        norm = np.linalg.norm(q, axis=0)
        q = q / np.where(norm > 0, norm, np.nan)
        w, x, y, z = q
        yaw = np.arctan2(2 * (w*z + x*y), 1 - 2 * (y*y + z*z))
        r['yaw_deg'] = np.degrees(yaw)
        r['yaw_rate_deg_s'] = np.degrees(get('vehicle_angular_velocity', 'xyz[2]'))
        vx, vy = get('vehicle_local_position', 'vx'), get('vehicle_local_position', 'vy')
        valid_velocity = get('vehicle_local_position', 'v_xy_valid')
        vx[valid_velocity == 0] = np.nan
        vy[valid_velocity == 0] = np.nan
        r['speed_m_s'] = np.hypot(vx, vy)
        r['forward_m_s'] = vx*np.cos(yaw) + vy*np.sin(yaw)
        r['back'] = np.where(np.isfinite(r['forward_m_s']),
                             ((r['forward_m_s'] < 0) & (r['speed_m_s'] > 0.15)).astype(float),
                             np.nan)

        lat, lon = get('vehicle_global_position', 'lat'), get('vehicle_global_position', 'lon')
        target_lat = get('position_setpoint_triplet', 'current.lat')
        target_lon = get('position_setpoint_triplet', 'current.lon')
        valid = ((r['nav'] == 3) & (get('position_setpoint_triplet', 'current.valid') == 1)
                 & (np.abs(lat) <= 90) & (np.abs(target_lat) <= 90)
                 & (np.abs(lon) <= 180) & (np.abs(target_lon) <= 180))
        lat, target_lat = np.radians(lat), np.radians(target_lat)
        dlat, dlon = target_lat - lat, np.radians(target_lon - lon)
        a = np.sin(dlat/2)**2 + np.cos(lat)*np.cos(target_lat)*np.sin(dlon/2)**2
        distance = 6371000.0 * 2 * np.arcsin(np.sqrt(np.clip(a, 0, 1)))
        bearing = np.degrees(np.arctan2(np.sin(dlon)*np.cos(target_lat),
                            np.cos(lat)*np.sin(target_lat) - np.sin(lat)*np.cos(target_lat)*np.cos(dlon)))
        r['distance_m'] = np.where(valid, distance, np.nan)
        r['bearing_deg'] = np.where(valid & (distance > 1e-6), bearing % 360, np.nan)
        r['heading_error_deg'] = wrap_deg(r['bearing_deg'] - r['yaw_deg'])
        return r


def fmt(value, decimals=2):
    return f'{value:.{decimals}f}' if np.isfinite(value) else 'n/a'


def corr_report(x, y, mask):
    good = mask & np.isfinite(x) & np.isfinite(y)
    value = correlation(x[good], y[good])
    sign = 'positive' if value > 0 else 'negative' if value < 0 else 'zero'
    return f'{sign} (r={value:.3f}, n={good.sum()})' if np.isfinite(value) else f'n/a (n={good.sum()}; insufficient or constant data)'


def wall_start(ulog, samples):
    gps = samples.topics.get('sensor_gps', {})
    utc = np.asarray(gps.get('time_utc_usec', []), dtype=float)
    good = np.flatnonzero(np.isfinite(utc) & (utc > 0))
    if len(good):
        i = good[0]
        seconds = utc[i]/1e6 - (float(gps['timestamp'][i]) - ulog.start_timestamp)/1e6
        source = 'sensor_gps.time_utc_usec'
    else:
        # PX4 time_ref_utc is UTC seconds minus seconds since boot.
        ref = ulog.msg_info_dict.get('time_ref_utc', 0)
        try:
            ref = float(ref)
        except (ValueError, TypeError):
            return 'n/a'
        if not np.isfinite(ref) or ref <= 0:
            return 'n/a'
        seconds = ref + ulog.start_timestamp/1e6
        source = 'time_ref_utc'
    try:
        return f'{datetime.fromtimestamp(seconds, timezone.utc).isoformat()} ({source})'
    except (ValueError, OverflowError, OSError):
        return 'n/a'


def summary(ulog, samples, duration):
    print('\nSummary (instance 0, latest-sample hold; correlations are observational)')
    print(f'Log start UTC: {wall_start(ulog, samples)}; duration: {duration:.3f} s')
    for param in ('PWM_MAIN_REV', 'SURGE_VEL_SETP', 'HEADING_P', 'NAV_ACC_RAD'):
        print(f'{param}: {ulog.initial_parameters.get(param, "n/a")}')
    times = samples.topics.get('vehicle_attitude', {}).get('timestamp', np.array([]))
    r = samples.calculate(times)
    steer = r['out1'] - 1500
    moving = r['speed_m_s'] > 0.2
    for label, mask in (('forward / not BACK', r['back'] == 0), ('BACK', r['back'] == 1)):
        print(f'Steering vs yaw rate ({label}, speed>0.2): '
              + corr_report(steer, r['yaw_rate_deg_s'], moving & mask))
    sources = np.unique(r['source'][np.isfinite(r['source'])])
    if not len(sources):
        print('Manual roll vs steering by source: n/a')
    for source in sources:
        label = 'RC' if source == 1 else 'mavlink/web' if source >= 2 else 'unknown'
        print(f'Manual roll vs steering (source {source:g} {label}): '
              + corr_report(r['roll'], steer, r['source'] == source))
    for label, mask in (('out3>1550', r['out3'] > 1550), ('out3<1450', r['out3'] < 1450)):
        values = r['forward_m_s'][mask & np.isfinite(r['forward_m_s'])]
        print(f'Mean signed forward speed ({label}): '
              f'{fmt(np.mean(values) if len(values) else np.nan)} m/s (n={len(values)})')
    error = r['heading_error_deg']
    values = np.abs(error[np.isfinite(error)])
    print('AUTO median |heading error|: '
          + fmt(np.median(values) if len(values) else np.nan) + f' deg (n={len(values)})')
    print('AUTO heading error vs yaw rate (positive = turning toward target): '
          + corr_report(error, r['yaw_rate_deg_s'], r['nav'] == 3))


def self_test():
    assert np.allclose(wrap_deg([0, 180, -180, 359, -359, 540]), [0, -180, -180, -1, 1, -180])
    assert wrap_deg(10 - 350) == 20
    assert wrap_deg(350 - 10) == -20
    assert np.isclose(correlation([1, 2, 3], [2, 4, 6]), 1)
    assert np.isclose(correlation([1, 2, 3, np.nan], [3, 2, 1, 9]), -1)
    assert np.isnan(correlation([1, 1, 1], [1, 2, 3]))
    assert np.isnan(correlation([1, 2], [1, 2]))
    assert np.isnan(correlation([], []))
    print('Self-test passed')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('file', nargs='?', help='PX4 .ulg file')
    parser.add_argument('--step', type=float, default=1.0, help='table interval in seconds (default: 1)')
    parser.add_argument('--csv', help='write the time table as CSV (n/a for unavailable values)')
    parser.add_argument('--self-test', action='store_true', help='check wrap/correlation helpers and exit')
    args = parser.parse_args()
    if args.self_test:
        self_test()
        return 0
    if not args.file:
        parser.error('a .ulg file is required unless --self-test is used')
    if not np.isfinite(args.step) or args.step <= 0:
        parser.error('--step must be finite and positive')
    try:
        ulog = ULog(args.file)
        samples = Samples(ulog)
        duration = (ulog.last_timestamp - ulog.start_timestamp)/1e6
        seconds = np.arange(0, duration + 1e-9, args.step)
        r = samples.calculate(ulog.start_timestamp + seconds*1e6)
        columns = ['nav', 'arm', 'source', 'rc1', 'rc3', 'roll', 'throttle', 'out1', 'out3',
                   'yaw_deg', 'yaw_rate_deg_s', 'speed_m_s', 'back', 'bearing_deg',
                   'distance_m', 'heading_error_deg']
        headers = ['time_s'] + columns
        print('nav/arm: PX4 numeric states; nav=3 AUTO; source=1 RC, >=2 mavlink/web')
        print('out1=steering PWM, out3=ESC PWM; BACK: speed>0.15 m/s and velocity >90 deg from heading')
        print(' '.join(headers))
        csv_file = open(args.csv, 'w', newline='', encoding='utf-8') if args.csv else None
        try:
            writer = csv.writer(csv_file) if csv_file else None
            if writer:
                writer.writerow(headers)
            for i, t in enumerate(seconds):
                row = [fmt(t, 3)]
                for name in columns:
                    value = r[name][i]
                    if name == 'back':
                        row.append('n/a' if not np.isfinite(value) else 'BACK' if value else '-')
                    else:
                        row.append(fmt(value, 0 if name in columns[:5] + ['out1', 'out3'] else 2))
                print(' '.join(row))
                if writer:
                    writer.writerow(row)
        finally:
            if csv_file:
                csv_file.close()
        summary(ulog, samples, duration)
    except (OSError, ValueError, KeyError, IndexError) as exc:
        print(f'Error: {exc}', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
