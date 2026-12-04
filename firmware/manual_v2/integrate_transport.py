#!/usr/bin/env python3
"""Integrate authenticated Manual authority TUNNEL into a reviewed PX4 copy.

Dry run by default. No key creation, build, installation or flash.
"""
import argparse
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parent
HANDLER = '''
	// ANSL authenticated Manual authority: never forward it to generic tunnel consumers.
	if (mavlink_tunnel.payload_type == ansl::MANUAL_TUNNEL_TYPE) {
		if (mavlink_tunnel.target_system != _mavlink->get_system_id()
		    || mavlink_tunnel.target_component != MAV_COMP_ID_AUTOPILOT1
		    || msg->sysid != ansl::MANUAL_EDGE_SYSTEM || msg->compid != ansl::MANUAL_EDGE_COMPONENT
		    || !ansl::manualAuthenticated(mavlink_tunnel.payload, mavlink_tunnel.payload_length,
					ANSL_MANUAL_AUTHORITY_KEY)) {
			return;
		}

		const uint64_t now = hrt_absolute_time();

		if (mavlink_tunnel.payload[4] == ansl::MANUAL_SYNC) {
			ansl_manual_status_s status{};

			if (!_ansl_manual_status_sub.copy(&status) || !status.epoch || !status.timestamp
			    || now < status.timestamp || now - status.timestamp >= 250000) {
				return;
			}

			mavlink_tunnel_t reply{};
			reply.payload_type = ansl::MANUAL_TUNNEL_TYPE;
			reply.target_system = msg->sysid;
			reply.target_component = msg->compid;
			reply.payload_length = ansl::MANUAL_REPLY_BYTES;
			memcpy(reply.payload, "AMA1", 4);
			reply.payload[4] = ansl::MANUAL_SYNC_REPLY;
			memcpy(reply.payload + 5, mavlink_tunnel.payload + 5, 16);
			ansl::manualPut64(reply.payload + 21, status.epoch);
			ansl::manualPut64(reply.payload + 29, now);
			ansl::manualSign(reply.payload, reply.payload_length, ANSL_MANUAL_AUTHORITY_KEY);
			mavlink_msg_tunnel_send_struct(_mavlink->get_channel(), &reply);

		} else if (mavlink_tunnel.payload_length == ansl::MANUAL_GRANT_BYTES
			   && mavlink_tunnel.payload[4] >= ansl::MANUAL_BEGIN
			   && mavlink_tunnel.payload[4] <= ansl::MANUAL_PREPARE) {
			ansl_manual_input_s input{};
			input.timestamp = now;
			input.source_system = msg->sysid;
			input.source_component = msg->compid;
			memcpy(input.payload, mavlink_tunnel.payload, sizeof(input.payload));
			_ansl_manual_input_pub.publish(input);
		}

		return;
	}
'''


def patch_receiver(cpp: str, header: str):
    if 'ANSL authenticated Manual authority' in cpp or 'ansl_manual_input' in header:
        raise ValueError('Manual authority transport is already integrated')
    anchor = '#include "mavlink_receiver.h"'
    if cpp.count(anchor) != 1:
        raise ValueError('expected receiver include')
    cpp = cpp.replace(anchor, anchor + '\n#include "../px4_simulink_app/ManualAuthorityWire.hpp"\n#include "../px4_simulink_app/ManualAuthorityKey.h"', 1)
    anchor = '\tmavlink_msg_tunnel_decode(msg, &mavlink_tunnel);'
    if cpp.count(anchor) != 1:
        raise ValueError('expected reviewed TUNNEL decode')
    cpp = cpp.replace(anchor, anchor + '\n' + HANDLER, 1)
    anchor = '#include <uORB/topics/mavlink_tunnel.h>'
    if header.count(anchor) != 1:
        raise ValueError('expected receiver tunnel uORB include')
    header = header.replace(anchor, anchor + '\n#include <uORB/Subscription.hpp>\n#include <uORB/topics/ansl_manual_input.h>\n#include <uORB/topics/ansl_manual_status.h>', 1)
    header, count = re.subn(r'(?m)^(\s*uORB::Publication<mavlink_tunnel_s>[^\n]+)$',
        r'\1\n\tuORB::Publication<ansl_manual_input_s> _ansl_manual_input_pub{ORB_ID(ansl_manual_input)};\n\tuORB::Subscription _ansl_manual_status_sub{ORB_ID(ansl_manual_status)};', header)
    if count != 1:
        raise ValueError('expected reviewed TUNNEL publisher')
    return cpp, header


def patch_messages(cmake: str):
    if 'AnslManual' in cmake or cmake.count('set(msg_files\n') != 1:
        raise ValueError('expected unmodified PX4 message list')
    return cmake.replace('set(msg_files\n', 'set(msg_files\n\tAnslManualInput.msg\n\tAnslManualStatus.msg\n', 1)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('target', type=Path)
    parser.add_argument('--write', action='store_true')
    args = parser.parse_args()
    receiver = args.target / 'src/modules/mavlink'
    cpp, header = patch_receiver((receiver / 'mavlink_receiver.cpp').read_text(),
                                 (receiver / 'mavlink_receiver.h').read_text())
    cmake = args.target / 'msg/CMakeLists.txt'
    files = {receiver / 'mavlink_receiver.cpp': cpp, receiver / 'mavlink_receiver.h': header,
             cmake: patch_messages(cmake.read_text())}
    for name in ['AnslManualInput.msg', 'AnslManualStatus.msg']:
        dest = args.target / 'msg' / name
        if dest.exists():
            raise ValueError('refusing to overwrite existing message: ' + str(dest))
        files[dest] = (ROOT / 'px4/msg' / name).read_text()
    if args.write:
        for path in files:
            if path.with_name(path.name + '.before-manual-authority').exists():
                raise ValueError('backup exists: ' + str(path))
        for path, content in files.items():
            if path.exists():
                path.with_name(path.name + '.before-manual-authority').write_bytes(path.read_bytes())
            path.write_text(content)
        print('Manual authority receiver/messages integrated; no build, deploy or flash.')
    else:
        print('Manual authority transport dry run passed; no files modified.')


if __name__ == '__main__':
    main()
