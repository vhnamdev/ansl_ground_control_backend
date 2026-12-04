"""Compile the actual patched PX4 selector; no Commander safety bypass."""
from pathlib import Path
import shutil
import subprocess
import tempfile
import integrate_manual_input

ROOT = Path(__file__).resolve().parent
BASE = Path('/tmp/ansl-authority-target-manual-control')
with tempfile.TemporaryDirectory(prefix='ansl-manual-selector-') as directory:
    d = Path(directory)
    shutil.copytree(BASE, d, dirs_exist_ok=True)
    shutil.copy('/tmp/ansl-authority-target-baseline/msg/CMakeLists.txt', d/'msg/CMakeLists.txt')
    for p, content in integrate_manual_input.changes(d).items(): p.write_text(content)
    headers = d/'headers/uORB/topics'
    headers.mkdir(parents=True)
    (headers/'manual_control_setpoint.h').write_text('''#pragma once
#include <stdint.h>
struct manual_control_setpoint_s {
 static constexpr uint8_t SOURCE_UNKNOWN=0,SOURCE_RC=1,SOURCE_MAVLINK_0=2,SOURCE_MAVLINK_1=3,SOURCE_MAVLINK_2=4,SOURCE_MAVLINK_3=5,SOURCE_MAVLINK_4=6,SOURCE_MAVLINK_5=7,SOURCE_ANSL_WEB=8;
 uint64_t timestamp{},timestamp_sample{},ansl_expires_at{};
 bool valid{};uint8_t data_source{};float roll{},pitch{},yaw{},throttle{};
};
''')
    (headers/'ansl_manual_status.h').write_text('#pragma once\n#include <stdint.h>\nstruct ansl_manual_status_s{uint64_t timestamp{},epoch{},ready_expires_at{};};\n')
    harness = d/'selector.cpp'
    harness.write_text('''#include "ManualControlSelector.hpp"
#include "ManualAuthorityInput.hpp"
#include <cassert>
int main(){
 const uint64_t now=1000000;
 ansl_manual_status_s status{};status.timestamp=now;status.epoch=123;status.ready_expires_at=now+200000;
 auto web=anslNeutralInput(status,now);
 assert(web.valid && web.throttle==-1.f && web.roll==0 && web.pitch==0 && web.yaw==0);
 ManualControlSelector selector;selector.setTimeout(500000);selector.setRcInMode(0);
 selector.updateWithNewInputSample(now,web,-2);assert(selector.setpoint().valid);
 selector.updateValidityOfChosenInput(now+199999);assert(selector.setpoint().valid);
 selector.updateValidityOfChosenInput(now+200000);assert(!selector.setpoint().valid);
 auto rc=web;rc.data_source=manual_control_setpoint_s::SOURCE_RC;rc.throttle=0;rc.roll=.5f;
 selector.updateWithNewInputSample(now,web,-2);selector.updateWithNewInputSample(now,rc,0);
 assert(selector.setpoint().data_source==manual_control_setpoint_s::SOURCE_RC);
 selector.updateWithNewInputSample(now,web,-2);assert(selector.setpoint().data_source==manual_control_setpoint_s::SOURCE_RC);
 for(int bad=0;bad<5;++bad){
  ManualControlSelector x;x.setTimeout(500000);auto p=web;
  if(bad==0)p.roll=.1f;
  if(bad==1)p.ansl_expires_at=now;
  if(bad==2)p.timestamp_sample=now+1;
  if(bad==3)p.ansl_expires_at=now+250001;
  if(bad==4)p.data_source=manual_control_setpoint_s::SOURCE_MAVLINK_0;
  x.updateWithNewInputSample(now,p,-2);assert(!x.setpoint().valid);
 }
 status.timestamp=now-250001;assert(!anslNeutralInput(status,now).valid);
 status.timestamp=now;status.epoch=0;assert(!anslNeutralInput(status,now).valid);
}
''')
    module = d/'src/modules/manual_control'
    subprocess.run(['g++','-std=c++14','-Wall','-Wextra','-Werror','-pedantic','-fsanitize=address,undefined','-fno-omit-frame-pointer','-I',str(d/'headers'),'-I',str(ROOT),'-I',str(module),str(module/'ManualControlSelector.cpp'),str(harness),'-o',str(d/'test')],check=True)
    subprocess.run([str(d/'test')],check=True)
    patched=(module/'ManualControl.cpp').read_text()
    assert '_ansl_physical_sample' in patched and '!physical.valid' in patched
    assert 'processStickArming(_selector.setpoint())' in patched
    # Source installation never edits Commander or arming requirements.
print('Actual PX4 selector neutral-source/RC-priority/deadline regressions PASS')
