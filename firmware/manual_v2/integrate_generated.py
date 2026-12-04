#!/usr/bin/env python3
"""Prepare source integration in the existing generated model; never builds/flashes.

Default is a dry run. --write is explicitly required to modify generated source.
The original SLX is never edited. Unknown model layouts fail closed.
"""
import argparse
from pathlib import Path
import re


def integrate(source: str) -> str:
    if '#include "UGVManualV2.h"' in source:
        raise ValueError('Manual V2 is already integrated; do not patch twice')
    header = '#include "UGVDockPx4ModeGate.h"'
    if source.count(header) != 1:
        raise ValueError('expected the reviewed PX4 mode gate include')
    source = source.replace(header, header + '\n#include "UGVManualV2.h"', 1)
    capture = re.search(r'(?m)^\s*commandValid = \(\([^\n]*\.lastFlags & 1U\) != 0U\);', source)
    if capture is None:
        raise ValueError('Dock state/armed capture anchor not found')
    source = source[:capture.start()] + '\n  ugv_manual_v2_capture(stateOk, yawRateTemp, armedOk);\n' + source[capture.start():]
    speed = re.search(r'(\w+_B)\.PFDockSpeedSelector', source)
    dock = re.search(r'(\w+_DW)\.owner', source)
    if speed is None or dock is None:
        raise ValueError('nominal speed or Dock ownership signal not found')
    ca = re.search(r"(?m)^\s*// MATLAB Function: '[^\n]*NUC CA Arbitration'", source)
    if ca is None:
        raise ValueError('unchanged downstream CA boundary not found')
    other = dock.group(1) + '.owner'
    if 'const UGVMissionV2Out mv2Out' in source:
        other += ' || mv2Out.owner'
    body = f'''
  // Manual input remains upstream of unchanged NUC CA arbitration.
  const ansl::ManualOut manualOut = ugv_manual_v2_step({other},
    px4ModeStatus.fresh && !px4ModeStatus.failsafe &&
    px4ModeStatus.manual,
    px4ModeStatus.fresh && !px4ModeStatus.failsafe);
  if (manualOut.owner) {{
    {speed.group(1)}.PFDockSpeedSelector = manualOut.speed;
    {speed.group(1)}.Switch_h = manualOut.heading;
  }}
'''
    source = source[:ca.start()] + body + source[ca.start():]
    anchor = source.find("// Logic: '<Root>/Controller_Enable_Manual_Gate'")
    if anchor < 0:
        raise ValueError('controller enable boundary not found')
    match = re.search(r'\bif\s*\(', source[anchor:])
    if match is None:
        raise ValueError('controller condition not found')
    start = anchor + match.end() - 1
    depth = 1
    end = start + 1
    while end < len(source) and depth:
        depth += (source[end] == '(') - (source[end] == ')')
        end += 1
    if depth:
        raise ValueError('unbalanced controller condition')
    condition = source[start+1:end-1]
    if 'px4ModeStatus.auto_mission' not in condition or '.sinphi' not in condition:
        raise ValueError('unexpected legacy RC/native mission gate')
    # Native waypoint execution uses actual AUTO.MISSION, not an RC selector.
    condition, count = re.subn(r'(\w+_B\.sinphi\s*!=\s*0\.0)', r'(px4ModeStatus.auto_mission || (\1))', condition)
    if count != 1:
        raise ValueError('expected exactly one legacy outer RC selector')
    replacement = 'px4ModeStatus.manual ? (!ugv_manual_v2_rc_on() && manualOut.owner && manualOut.enable) : (manualOut.owner ? manualOut.enable : (' + condition + '))'
    source = source[:start+1] + replacement + source[end-1:]
    for switch, threshold, output in [('Switch', 'Switch_Threshold_p', 'delta_sat'),
                                      ('Switch1', 'Switch1_Threshold', 'Fx_sat')]:
        pattern = (r"(// Switch: '<S12>/" + switch + r"' incorporates:[\s\S]*?\bif\s*\()"
                   r'(\w+_B\.sinphi\s*>\s*\w+_P\.' + threshold + r')'
                   r'(\)\s*\{\s*\w+_B\.\w+\s*=\s*\w+_B\.' + output + r';)')
        # RC MANUAL always selects the physical path, irrespective of CH6/sinphi.
        source, count = re.subn(pattern, lambda m: m[1] +
            '(px4ModeStatus.manual ? !ugv_manual_v2_rc_on() : '
            '(manualOut.owner || px4ModeStatus.auto_mission || (' + m[2] + ')))' + m[3], source)
        if count != 1:
            raise ValueError('expected reviewed steering/drive selector: ' + switch)
    permission = source.find("// Switch: '<Root>/UGV M1 Neutral Gate'")
    if permission < 0:
        raise ValueError('expected reviewed actuator output permission boundary')
    tail, count = re.subn(r'!\((\w+_B\.Switch_h\s*!=\s*0\.0)\)', lambda m:
        '!(manualOut.owner && !ugv_manual_v2_rc_on() ? manualOut.enable : '
        '(px4ModeStatus.manual && !ugv_manual_v2_rc_on() ? false : (' + m[1] + ')))',
        source[permission:], count=1)
    if count != 1:
        raise ValueError('expected reviewed CH5 source permission operand')
    source = source[:permission] + tail
    terminate = '  ugv_dock_px4_mode_gate_terminate();'
    if source.count(terminate) != 1:
        raise ValueError('expected reviewed model termination hook')
    return source.replace(terminate, '  ugv_manual_v2_terminate();\n' + terminate, 1)


def integrate_cmake(text: str) -> str:
    if 'UGVManualV2.cpp' in text:
        raise ValueError('Manual V2 build source already present')
    anchor = 'UGVDockPx4ModeGate.cpp'
    if text.count(anchor) != 1:
        raise ValueError('expected reviewed CMake source anchor')
    return text.replace(anchor, anchor + '\n   UGVManualV2.cpp')


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('generated_cpp', type=Path)
    parser.add_argument('--cmake', type=Path, required=True)
    parser.add_argument('--write', action='store_true')
    args = parser.parse_args()
    cpp = integrate(args.generated_cpp.read_text())
    cmake = integrate_cmake(args.cmake.read_text())
    if args.write:
        # Both transformations validate before either original is changed.
        for path, text in [(args.generated_cpp, cpp), (args.cmake, cmake)]:
            backup = path.with_suffix(path.suffix + '.before-manual-v2')
            if backup.exists():
                raise ValueError(f'backup already exists: {backup}')
        for path, text in [(args.generated_cpp, cpp), (args.cmake, cmake)]:
            path.with_suffix(path.suffix + '.before-manual-v2').write_bytes(path.read_bytes())
            path.write_text(text)
        print('Generated source/CMake patched. No build, deployment or flash performed.')
    else:
        print('Dry-run validation passed; no files modified.')


if __name__ == '__main__':
    main()
