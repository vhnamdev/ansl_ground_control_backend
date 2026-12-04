"""Host compile of actual inserted MAVLink handler with transport/uORB doubles."""
import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent
SHA = Path(os.environ.get('MAVLINK_SHA_DIR', '/home/ansl/miniconda3/envs/multi_agent_ugv/lib/python3.10/site-packages/pymavlink/generator/C/include_v2.0'))
spec = importlib.util.spec_from_file_location('transport_patch', ROOT / 'integrate_transport.py')
patch = importlib.util.module_from_spec(spec)
spec.loader.exec_module(patch)
CPP = '''#include "mavlink_receiver.h"
void MavlinkReceiver::handle_message_tunnel(mavlink_message_t *msg) {
 mavlink_tunnel_t mavlink_tunnel;
\tmavlink_msg_tunnel_decode(msg, &mavlink_tunnel);
 ++genericPublished;
}
'''
HEADER = '''#include <uORB/topics/mavlink_tunnel.h>
\tuORB::Publication<mavlink_tunnel_s> _mavlink_tunnel_pub{ORB_ID(mavlink_tunnel)};
'''

class TransportIntegration(unittest.TestCase):
 def test_reject_unknown_or_already_integrated(self):
  cpp, header = patch.patch_receiver(CPP, HEADER)
  with self.assertRaises(ValueError): patch.patch_receiver(cpp, header)
  with self.assertRaises(ValueError): patch.patch_receiver(CPP.replace('mavlink_msg_tunnel_decode', 'changed'), HEADER)
  with self.assertRaises(ValueError): patch.patch_receiver(CPP, HEADER.replace('Publication', 'changed'))
  cmake = patch.patch_messages('set(msg_files\n\tActionRequest.msg\n)')
  self.assertIn('AnslManualInput.msg', cmake)
  with self.assertRaises(ValueError): patch.patch_messages(cmake)

 def test_handler_authenticates_target_source_sync_and_grant_queue(self):
  cpp, _ = patch.patch_receiver(CPP, HEADER)
  cpp = cpp[cpp.index('void MavlinkReceiver::'):]
  prefix = r'''
#include "ManualAuthorityWire.hpp"
#include <cassert>
static constexpr uint8_t ANSL_MANUAL_AUTHORITY_KEY[32] = {0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31};
constexpr uint8_t MAV_COMP_ID_AUTOPILOT1=1;
struct mavlink_tunnel_t{uint16_t payload_type{};uint8_t target_system{},target_component{},payload_length{},payload[128]{};};
struct mavlink_message_t{uint8_t sysid=254,compid=191;mavlink_tunnel_t tunnel;};
struct ansl_manual_input_s{uint64_t timestamp{};uint8_t source_system{},source_component{},payload[119]{};};
struct ansl_manual_status_s{uint64_t timestamp{},epoch{};};
uint64_t now=1000000;
uint64_t hrt_absolute_time(){return now;}
unsigned replies=0,inputs=0,genericPublished=0;
mavlink_tunnel_t reply{};ansl_manual_input_s input{};
void mavlink_msg_tunnel_decode(mavlink_message_t*msg,mavlink_tunnel_t*out){*out=msg->tunnel;}
void mavlink_msg_tunnel_send_struct(int,const mavlink_tunnel_t*out){++replies;reply=*out;}
struct Mavlink{uint8_t get_system_id(){return 1;}int get_channel(){return 0;}};
class MavlinkReceiver {
public:
 Mavlink* _mavlink;
 struct Status{ansl_manual_status_s value{1000000,123};bool available=true;bool copy(ansl_manual_status_s*out){*out=value;return available;}} _ansl_manual_status_sub;
 struct Input{void publish(const ansl_manual_input_s&out){++inputs;input=out;}} _ansl_manual_input_pub;
 void handle_message_tunnel(mavlink_message_t*);
};
'''
  suffix = r'''
int main(){
 Mavlink mav;MavlinkReceiver r;r._mavlink=&mav;
 mavlink_message_t msg;auto&t=msg.tunnel;
 t.payload_type=ansl::MANUAL_TUNNEL_TYPE;t.target_system=1;t.target_component=1;t.payload_length=53;
 memcpy(t.payload,"AMA1",4);t.payload[4]=1;for(unsigned i=0;i<16;++i)t.payload[5+i]=uint8_t(i);
 ansl::manualSign(t.payload,53,ANSL_MANUAL_AUTHORITY_KEY);
 r.handle_message_tunnel(&msg);assert(replies==1 && inputs==0 && genericPublished==0);
 assert(reply.payload_length==69 && reply.target_system==254 && reply.target_component==191);
 assert(ansl::manualAuthenticated(reply.payload,69,ANSL_MANUAL_AUTHORITY_KEY));
 assert(!memcmp(reply.payload+5,t.payload+5,16));
 assert(ansl::manualU64(reply.payload+21)==123 && ansl::manualU64(reply.payload+29)==now);
 t.target_system=0;r.handle_message_tunnel(&msg);assert(replies==1);t.target_system=1;
 t.target_component=0;r.handle_message_tunnel(&msg);assert(replies==1);t.target_component=1;
 msg.sysid=1;r.handle_message_tunnel(&msg);assert(replies==1);msg.sysid=254;
 msg.compid=190;r.handle_message_tunnel(&msg);assert(replies==1);msg.compid=191;
 t.payload[52]^=1;r.handle_message_tunnel(&msg);assert(replies==1);t.payload[52]^=1;
 r._ansl_manual_status_sub.value.timestamp=now-250000;r.handle_message_tunnel(&msg);assert(replies==1);
 r._ansl_manual_status_sub.value.timestamp=now+1;r.handle_message_tunnel(&msg);assert(replies==1);
 r._ansl_manual_status_sub.value.timestamp=now;r._ansl_manual_status_sub.value.epoch=0;
 r.handle_message_tunnel(&msg);assert(replies==1);
 t.payload_length=119;t.payload[4]=3;ansl::manualSign(t.payload,119,ANSL_MANUAL_AUTHORITY_KEY);
 r.handle_message_tunnel(&msg);assert(inputs==1 && genericPublished==0);
 assert(input.timestamp==now && input.source_system==254 && input.source_component==191 && !memcmp(input.payload,t.payload,119));
 t.payload[118]^=1;r.handle_message_tunnel(&msg);assert(inputs==1);t.payload[118]^=1;
 t.payload_length=118;r.handle_message_tunnel(&msg);assert(inputs==1);
 t.payload_type=0;r.handle_message_tunnel(&msg);assert(genericPublished==1);
}
'''
  with tempfile.TemporaryDirectory(prefix='ansl-manual-transport-') as directory:
   path=Path(directory)
   (path/'handler.cpp').write_text(prefix+cpp+suffix)
   subprocess.run(['g++','-std=c++14','-Wall','-Wextra','-Werror','-pedantic','-fsanitize=address,undefined','-fno-omit-frame-pointer',
                   '-I',str(ROOT),'-I',str(SHA),str(path/'handler.cpp'),'-o',str(path/'handler')],check=True)
   subprocess.run([str(path/'handler')],check=True)

if __name__ == '__main__': unittest.main()
