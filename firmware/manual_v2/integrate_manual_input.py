#!/usr/bin/env python3
"""Connect signed neutral Web readiness through PX4's normal manual selector.

Preserves Commander checks and all legacy input settings. No parameter writes.
"""
import argparse
from pathlib import Path

ROOT = Path(__file__).resolve().parent

def once(text, old, new):
    if text.count(old) != 1:
        raise ValueError('unknown/already patched manual-input anchor: ' + old[:60])
    return text.replace(old, new, 1)

def changes(target):
    module = target / 'src/modules/manual_control'
    files = {}
    p = target / 'msg/ManualControlSetpoint.msg'
    text = p.read_text()
    text = once(text, 'uint8 data_source', 'uint8 SOURCE_ANSL_WEB = 8 # internal authenticated neutral source, never raw MAVLink\nuint64 ansl_expires_at # receiver-monotonic signed grant deadline\n\nuint8 data_source')
    files[p] = text
    p = module / 'ManualControlSelector.cpp'
    text = p.read_text()
    text = once(text, 'const bool start_using_new_input = !_setpoint.valid;', '''const bool start_using_new_input = !_setpoint.valid;
	const bool physical_rc_priority = input.data_source == manual_control_setpoint_s::SOURCE_RC
		&& _setpoint.data_source == manual_control_setpoint_s::SOURCE_ANSL_WEB && input.valid;''')
    text = once(text, '(update_existing_input || start_using_new_input)', '(update_existing_input || start_using_new_input || physical_rc_priority)')
    text = once(text, '\t// Check for timeout', '''	// Authenticated neutral Web source has its own absolute deadline. It does
	// not relax any Commander arming/health requirement or legacy source rule.
	if (input.data_source == manual_control_setpoint_s::SOURCE_ANSL_WEB) {
		return input.valid && input.timestamp_sample <= now && input.ansl_expires_at > now
			&& input.ansl_expires_at - now <= 250000 && input.roll >= 0.f && input.roll <= 0.f
			&& input.pitch >= 0.f && input.pitch <= 0.f && input.yaw >= 0.f && input.yaw <= 0.f
			&& input.throttle >= -1.f && input.throttle <= -1.f;
	}
	// Check for timeout''')
    text = once(text, 'const bool source_rc_matched = (_rc_in_mode == 0)', 'const bool source_rc_matched = ((_rc_in_mode == 0) || (_setpoint.data_source == manual_control_setpoint_s::SOURCE_ANSL_WEB))')
    files[p] = text
    p = module / 'ManualControl.hpp'
    text = p.read_text()
    text = once(text, '#include <uORB/topics/manual_control_setpoint.h>', '#include <uORB/topics/manual_control_setpoint.h>\n#include <uORB/topics/ansl_manual_status.h>\n#include <uORB/topics/ansl_physical_rc.h>')
    text = once(text, '\tuORB::Publication<manual_control_setpoint_s> _manual_control_setpoint_pub', '''	uORB::SubscriptionCallbackWorkItem _ansl_manual_status_sub{this, ORB_ID(ansl_manual_status)};
	uORB::Publication<ansl_physical_rc_s> _ansl_physical_rc_pub{ORB_ID(ansl_physical_rc)};
	manual_control_setpoint_s _ansl_physical_sample{};
	uORB::Publication<manual_control_setpoint_s> _manual_control_setpoint_pub''')
    files[p] = text
    p = module / 'ManualControl.cpp'
    text = p.read_text()
    text = once(text, '#include "ManualControl.hpp"', '#include "ManualControl.hpp"\n#include "../px4_simulink_app/ManualAuthorityInput.hpp"')
    text = once(text, '\tScheduleNow();', '\t_ansl_manual_status_sub.registerCallback();\n\tScheduleNow();')
    text = once(text, '\t\tScheduleClear();', '\t\t_ansl_manual_status_sub.unregisterCallback();\n\t\tScheduleClear();')
    text = once(text, '\t\t\t_selector.updateWithNewInputSample(now, manual_control_input, i);', '''			if (manual_control_input.data_source == manual_control_setpoint_s::SOURCE_RC) {
				_ansl_physical_sample = manual_control_input;
			}
			_selector.updateWithNewInputSample(now, manual_control_input, i);''')
    text = once(text, '\tmanual_control_switches_s switches;', '''	// This heartbeat watches physical RC only; Web input cannot mask RC absence.
	ansl_physical_rc_s physical{};
	physical.timestamp = now;
	physical.valid = _ansl_physical_sample.valid && _ansl_physical_sample.timestamp_sample
		&& now >= _ansl_physical_sample.timestamp_sample
		&& now - _ansl_physical_sample.timestamp_sample < 300000;
	_ansl_physical_rc_pub.publish(physical);
	ansl_manual_status_s status{};
	if (_ansl_manual_status_sub.copy(&status)) {
		const auto web = anslNeutralInput(status, now);
		if (!physical.valid) {
			_selector.updateWithNewInputSample(now, web, -2);
		}
	}

	manual_control_switches_s switches;''')
    text = once(text, '\tScheduleDelayed(200_ms);', '\tScheduleDelayed(_selector.setpoint().data_source == manual_control_setpoint_s::SOURCE_ANSL_WEB ? 20_ms : 200_ms);')
    files[p] = text
    p = target / 'msg/CMakeLists.txt'
    text = p.read_text()
    files[p] = once(text, 'set(msg_files\n', 'set(msg_files\n\tAnslPhysicalRc.msg\n')
    p = target / 'msg/AnslPhysicalRc.msg'
    if p.exists(): raise ValueError('physical RC topic already exists')
    files[p] = (ROOT / 'px4/msg/AnslPhysicalRc.msg').read_text()
    return files

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('target', type=Path)
    parser.add_argument('--write', action='store_true')
    args = parser.parse_args()
    files = changes(args.target)
    if args.write:
        for p in files:
            if p.with_name(p.name + '.before-ansl-manual-input').exists():
                raise ValueError('backup already exists: ' + str(p))
        for p, text in files.items():
            if p.exists(): p.with_name(p.name + '.before-ansl-manual-input').write_bytes(p.read_bytes())
            p.write_text(text)
        print('Signed neutral manual-source readiness integrated; Commander checks unchanged.')
    else:
        print('Manual-source readiness dry run PASS; no files changed.')

if __name__ == '__main__': main()
