"""Compile/run authenticated glue with uORB doubles; not a target firmware build."""
from pathlib import Path
import os
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parent
SHA = Path(os.environ.get('MAVLINK_SHA_DIR', '/home/ansl/miniconda3/envs/multi_agent_ugv/lib/python3.10/site-packages/pymavlink/generator/C/include_v2.0'))
headers = {
 'ManualAuthorityKey.h': '#pragma once\n#include <stdint.h>\nstatic constexpr uint8_t ANSL_MANUAL_AUTHORITY_KEY[32] = {' + ','.join(map(str, range(32))) + '};\n',
 'drivers/drv_hrt.h': '#pragma once\n#include <stdint.h>\nuint64_t hrt_absolute_time();\n',
 'uORB/uORB.h': '''#pragma once
using orb_advert_t=void*;
#define ORB_ID(x) id_##x
constexpr int id_ansl_manual_input=1,id_input_rc=2,id_debug_key_value=3,id_ansl_physical_rc=4,id_ansl_manual_status=5;
int orb_subscribe(int);int orb_unsubscribe(int);int orb_check(int,bool*);int orb_copy(int,int,void*);
orb_advert_t orb_advertise(int,const void*);int orb_publish(int,orb_advert_t,const void*);int orb_unadvertise(orb_advert_t);
''',
 'uORB/topics/ansl_manual_input.h': '#pragma once\n#include <stdint.h>\nstruct ansl_manual_input_s{uint64_t timestamp{};uint8_t source_system{},source_component{},payload[119]{};};\n',
 'uORB/topics/ansl_manual_status.h': '#pragma once\n#include <stdint.h>\nstruct ansl_manual_status_s{uint64_t timestamp{},epoch{},ready_expires_at{};};\n',
 'uORB/topics/debug_key_value.h': '#pragma once\n#include <stdint.h>\nstruct debug_key_value_s{uint64_t timestamp{};char key[10]{};float value{};};\n',
 'uORB/topics/input_rc.h': '''#pragma once
#include <stdint.h>
struct input_rc_s{static constexpr uint8_t RC_INPUT_SOURCE_UNKNOWN=0,RC_INPUT_SOURCE_MAVLINK=6;uint64_t timestamp{},timestamp_last_signal{};uint8_t input_source{};bool rc_lost{},rc_failsafe{};};
''',
 'uORB/topics/ansl_physical_rc.h': '#pragma once\n#include <stdint.h>\nstruct ansl_physical_rc_s{uint64_t timestamp{};bool valid{};};\n',
}
harness = r'''
#include "UGVManualV2.h"
#include "ManualAuthorityWire.hpp"
#include "ManualAuthorityKey.h"
#include <uORB/uORB.h>
#include <uORB/topics/input_rc.h>
#include <uORB/topics/ansl_physical_rc.h>
#include <uORB/topics/ansl_manual_input.h>
#include <uORB/topics/ansl_manual_status.h>
#include <uORB/topics/debug_key_value.h>
#include <cassert>
#include <cstring>
#include <deque>
#include <fcntl.h>
#include <unistd.h>
uint64_t now=999999,entropy=100;
bool rngFailure=false;
int ansl_test_open(const char*,int,...){return rngFailure ? -1 : 99;}
ssize_t ansl_test_read(int,void*p,size_t count){assert(count==8);std::memcpy(p,&entropy,8);++entropy;return 8;}
int ansl_test_close(int){return 0;}
uint64_t hrt_absolute_time(){return now;}
input_rc_s rx{};ansl_physical_rc_s flags{};debug_key_value_s report{};ansl_manual_status_s status{};bool updated[6]{};
std::deque<ansl_manual_input_s> input;
unsigned subscriptions=0,unsubscriptions=0,advertisements=0,unadvertisements=0;
int orb_subscribe(int id){++subscriptions;return id;}int orb_unsubscribe(int){++unsubscriptions;return 0;}
int orb_check(int fd,bool*out){*out=fd==id_ansl_manual_input ? !input.empty() : updated[fd];return 0;}
int orb_copy(int id,int,void*out){
 if(id==id_input_rc)std::memcpy(out,&rx,sizeof(rx));
 else if(id==id_ansl_physical_rc)std::memcpy(out,&flags,sizeof(flags));
 else if(id==id_ansl_manual_input){std::memcpy(out,&input.front(),sizeof(input.front()));input.pop_front();}
 updated[id]=false;return 0;
}
void publish(int id,const void*p){
 if(id==id_debug_key_value)std::memcpy(&report,p,sizeof(report));
 else {assert(id==id_ansl_manual_status);std::memcpy(&status,p,sizeof(status));}
}
orb_advert_t orb_advertise(int id,const void*p){++advertisements;publish(id,p);return reinterpret_cast<void*>(uintptr_t(id));}
int orb_publish(int id,orb_advert_t,const void*p){publish(id,p);return 0;}
int orb_unadvertise(orb_advert_t){++unadvertisements;return 0;}
void crc(uint8_t*p){
 uint16_t v=0xffff;
 for(unsigned i=0;i<22;++i){v^=uint16_t(p[i])<<8;for(unsigned j=0;j<8;++j)v=v&0x8000 ? uint16_t((v<<1)^0x1021) : uint16_t(v<<1);}
 p[22]=uint8_t(v);p[23]=uint8_t(v>>8);
}
void queue(uint8_t type,uint64_t epoch,uint64_t seq,uint8_t session=2,uint16_t takeover=123){
 ansl_manual_input_s value{};value.timestamp=now;value.source_system=254;value.source_component=191;
 uint8_t*p=value.payload;std::memcpy(p,"AMA1",4);p[4]=type;
 ansl::manualPut64(p+5,epoch);ansl::manualPut64(p+13,seq);ansl::manualPut64(p+21,now+100000);
 p[29]=1;p[45]=session;p[61]=uint8_t(takeover);p[62]=uint8_t(takeover>>8);
 const unsigned char b[]={0xaa,0x55,0x02,0x07,0xcd,0xcc,0x4c,0x3e,0xcd,0xcc,0xcc,0xbd,0x1b,0x2f,0x5d,0x3d,0x01,0x02,0x0b,0x00,0x7b,0x00,0x89,0x5b};
 std::memcpy(p+63,b,24);p[66]=uint8_t(seq);p[83]=uint8_t(takeover);p[84]=uint8_t(takeover>>8);
 if(type==ansl::MANUAL_PREPARE)std::memset(p+67,0,8);
 if(type==ansl::MANUAL_END){std::memset(p+67,0,8);p[80]=6;p[81]=17;}
 crc(p+63);ansl::manualSign(p,119,ANSL_MANUAL_AUTHORITY_KEY);input.push_back(value);
}
void off(){flags.timestamp=now;flags.valid=false;updated[id_ansl_physical_rc]=true;}
int main(){
 off();ugv_manual_v2_capture(true,0,true);auto out=ugv_manual_v2_step(false,true);
 assert(!out.owner && !out.enable && status.epoch==0 && entropy==100);
 now=1000000;off();out=ugv_manual_v2_step(false,true);
 assert(!out.owner && !out.enable && out.speed==0.f);
 assert(std::strcmp(report.key,"ANSL_RC")==0 && report.value==1 && status.epoch==100);
 ugv_manual_v2_capture(true,0,false);
 queue(ansl::MANUAL_PREPARE,status.epoch,1);
 out=ugv_manual_v2_step(false,true);
 assert(!out.owner && !out.enable && status.ready_expires_at>now);
 assert(report.value==1); // Web readiness never reports physical RC as ON.
 ugv_manual_v2_capture(true,0,true);
 queue(3,status.epoch,1);out=ugv_manual_v2_step(false,true);
 assert(out.owner && out.enable && fabsf(out.speed-.2f)<1e-6f);
 const float firstHeading=out.heading;
 queue(4,status.epoch,2);queue(4,status.epoch,3);out=ugv_manual_v2_step(false,true);
 assert(input.empty() && out.enable && fabsf(out.heading-firstHeading+.0004f)<1e-7f);
 queue(4,status.epoch,4);input.back().payload[118]^=1;
 queue(4,status.epoch,5);input.back().source_system=1;
 out=ugv_manual_v2_step(false,true);assert(out.enable);
 const uint64_t oldEpoch=status.epoch;
 now+=100000;off();out=ugv_manual_v2_step(false,true);
 assert(!out.owner && !out.enable && status.epoch==oldEpoch+1);
 queue(3,oldEpoch,6);out=ugv_manual_v2_step(false,true);assert(!out.enable);
 queue(3,status.epoch,7,3,124);out=ugv_manual_v2_step(false,true);assert(out.enable);
 // Local RC preemption retires authority immediately, independent of Edge/UI.
 now+=100000;rx.timestamp=rx.timestamp_last_signal=now;rx.input_source=9;updated[id_input_rc]=true;
 out=ugv_manual_v2_step(false,true);assert(!out.owner && !out.enable && report.value==2);assert(ugv_manual_v2_rc_on());
 // RC loss restores link evidence only, not the previous grant or session.
 now+=100000;rx.timestamp=now;rx.rc_lost=true;updated[id_input_rc]=true;
 out=ugv_manual_v2_step(false,true);assert(!out.owner && !out.enable && report.value==1);
 queue(3,status.epoch,8,4,125);out=ugv_manual_v2_step(false,true);assert(out.enable);
 queue(5,status.epoch,9,4,125);out=ugv_manual_v2_step(false,true);assert(!out.owner && !out.enable);
 queue(4,status.epoch-1,10,4,125);out=ugv_manual_v2_step(false,true);assert(!out.enable);
 // Restart rejects queued old BEGIN, generates a fresh boot epoch and clears RC evidence.
 const uint64_t beforeRestart=status.epoch;queue(3,beforeRestart,11,5,126);
 ugv_manual_v2_terminate();assert(!ugv_manual_v2_rc_on());
 assert(subscriptions==3 && unsubscriptions==3 && advertisements==2 && unadvertisements==2);
 out=ugv_manual_v2_step(false,true);
 assert(!out.owner && !out.enable && out.speed==0.f && report.value==0);
 assert(status.epoch!=beforeRestart && subscriptions==6 && advertisements==4);
 ugv_manual_v2_terminate();ugv_manual_v2_terminate();
 assert(unsubscriptions==6 && unadvertisements==4);
 rngFailure=true;out=ugv_manual_v2_step(false,true);assert(!out.enable && status.epoch==0);
 ugv_manual_v2_terminate();
}
'''
with tempfile.TemporaryDirectory(prefix='ansl-manual-px4-glue-') as directory:
 d=Path(directory)
 for name,text in headers.items():
  p=d/name;p.parent.mkdir(parents=True,exist_ok=True);p.write_text(text)
 (d/'glue_test.cpp').write_text(harness)
 subprocess.run(['g++','-std=c++14','-Wall','-Wextra','-Werror','-pedantic','-fsanitize=address,undefined','-fno-omit-frame-pointer',
                 '-Dopen=ansl_test_open','-Dread=ansl_test_read','-Dclose=ansl_test_close','-I',str(d),'-I',str(ROOT),'-I',str(SHA),
                 str(ROOT/'UGVManualV2.cpp'),str(d/'glue_test.cpp'),'-o',str(d/'glue-test')],check=True)
 subprocess.run([str(d/'glue-test')],check=True)
print('Authenticated PX4 glue/uORB queue regressions passed (not target firmware)')
