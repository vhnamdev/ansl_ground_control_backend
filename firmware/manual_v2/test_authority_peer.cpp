// Consumes actual Go ApplyAuthorizedSetpoint bytes, never a robot transport.
#include "ManualAuthorityReceiver.hpp"
#include <cassert>
#include <cstdio>

int main(int argc, char **argv) {
  assert(argc == 2);
  FILE *file = fopen(argv[1], "rb");
  assert(file);
  uint8_t bytes[6][119];
  assert(fread(bytes, 1, sizeof(bytes), file) == sizeof(bytes));
  assert(fgetc(file) == EOF);
  assert(fclose(file) == 0);
  const uint8_t key[32] = {0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,
                           16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31};
  const uint64_t clocks[3] = {1000000,1050000,1060000};
  const uint64_t deadlines[3] = {1198000,1148000,1158000};
  const float speeds[3] = {.2f,.1f,0.f};
  ansl::ManualAuthorityReceiver receiver(123,key);
  ansl::ManualV2Core core;
  float motion[24]{};
  for (unsigned i=0;i<3;++i) {
    assert(bytes[i][4] == i+3);
    assert(ansl::manualU64(bytes[i]+5) == 123);
    assert(ansl::manualU64(bytes[i]+13) == i+1);
    assert(ansl::manualU64(bytes[i]+21) == deadlines[i]);
    const auto result=receiver.receive(bytes[i],119,254,191,clocks[i],true,motion);
    assert(result == (i==2 ? receiver.Ended : receiver.Motion));
    assert(receiver.live(clocks[i]) == (i!=2));
    if (i==0)
      core=ansl::ManualV2Core{};
    core.step(motion,0x4d41,i!=2,true,0,true,ansl::RcLink::Off,true,true,false,
              receiver.live(clocks[i]),0.f);
    const auto out=core.step(motion,0x4d41,false,true,0,true,ansl::RcLink::Off,
                            true,true,false,receiver.live(clocks[i]));
    assert(out.owner == (i!=2));
    assert(fabsf(out.speed-speeds[i]) < 1e-6f);
    // Go converts FLU left-positive yaw exactly once, before firmware integration.
    if (i==0) assert(fabsf(out.heading+.0004f) < 1e-7f);
    if (i==1) assert(fabsf(out.heading+.0002f) < 1e-7f);
  }
  assert(receiver.epoch(clocks[2]) == 124);
  assert(receiver.receive(bytes[0],119,254,191,1060001,true,motion)==receiver.Rejected);
  assert(!receiver.live(1060001));
  // A distinct session proves the synthetic STOP END has a valid motion CRC/ID.
  ansl::ManualAuthorityReceiver stopped(123,key);
  assert(stopped.receive(bytes[3],119,254,191,1000000,true,motion)==stopped.Motion);
  assert(stopped.live(1000000));
  assert(stopped.receive(bytes[4],119,254,191,1000001,true,motion)==stopped.Ended);
  assert(!stopped.live(1000001));
  assert(stopped.epoch(1000001)==124);
  // Original signed deadline is absolute: delivery at expiry does not restart TTL.
  ansl::ManualAuthorityReceiver delayed(123,key);
  assert(delayed.receive(bytes[0],119,254,191,1198000,true,motion)==delayed.Rejected);
  assert(!delayed.live(1198000));
  ansl::ManualAuthorityReceiver ready(123,key);
  assert(ready.receive(bytes[5],119,254,191,1000000,false,motion,true)==ready.Prepared);
  assert(!ready.live(1000000) && ready.readyDeadline(1000000)==1248000);
  ansl::ManualV2Core neutralCore;
  auto neutral=neutralCore.step(motion,0x4d41,false,true,0,true,ansl::RcLink::Off,true,true,false,ready.driving(1000000));
  assert(!neutral.owner && !neutral.enable && neutral.speed==0);
  assert(ready.receive(bytes[5],119,254,191,1000001,false,motion,true)==ready.Rejected);
  ready.invalidateReadiness();assert(ready.readyDeadline(1000001)==0);

}
