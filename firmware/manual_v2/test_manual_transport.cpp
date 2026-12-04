#include "ManualAuthorityReceiver.hpp"
#include <cassert>

static const uint8_t key[32] = {0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,
                               16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31};
void putFloat(uint8_t *p, float f) {
  uint32_t bits;
  memcpy(&bits, &f, 4);
  for (unsigned i = 0; i < 4; ++i) p[i] = uint8_t(bits >> (8*i));
}
void packet(uint8_t *p, uint16_t id, uint8_t seq, bool begin, bool end) {
  memset(p, 0, 24);
  p[0]=0xaa;p[1]=0x55;p[2]=2;p[3]=seq;
  putFloat(p+4,end ? 0.f : .2f);putFloat(p+8,end ? 0.f : .1f);putFloat(p+12,.004f);
  p[16]=1;p[17]=end ? 6 : 2;p[18]=end ? 17 : begin ? 11 : 9;
  p[20]=uint8_t(id);p[21]=uint8_t(id>>8);
  uint16_t crc=0xffff;
  for(unsigned i=0;i<22;++i) {
    crc^=uint16_t(p[i])<<8;
    for(unsigned j=0;j<8;++j) crc=crc&0x8000 ? uint16_t((crc<<1)^0x1021) : uint16_t(crc<<1);
  }
  p[22]=uint8_t(crc);p[23]=uint8_t(crc>>8);
}
void grant(uint8_t *p, uint8_t type, uint64_t epoch, uint64_t seq,
           uint64_t until, uint8_t input=2, uint16_t id=123) {
  memset(p,0,119);memcpy(p,"AMA1",4);p[4]=type;
  ansl::manualPut64(p+5,epoch);ansl::manualPut64(p+13,seq);ansl::manualPut64(p+21,until);
  p[29]=1;p[45]=input;p[61]=uint8_t(id);p[62]=uint8_t(id>>8);
  packet(p+63,id,uint8_t(seq),type==ansl::MANUAL_BEGIN,type==ansl::MANUAL_END);
  ansl::manualSign(p,119,key);
}
int main() {
  uint8_t sync[53]{};memcpy(sync,"AMA1",4);sync[4]=1;
  for(unsigned i=0;i<16;++i)sync[5+i]=uint8_t(i);
  ansl::manualSign(sync,sizeof(sync),key);
  // Python hmac/hashlib SHA256 reference, independent of MAVLink implementation.
  const uint8_t expected[32]={0x06,0x1c,0xb7,0x69,0x19,0xc2,0x0f,0xfd,0xc2,0x96,0x59,0xba,0xf3,0x6e,0xfd,0x25,0xed,0xe2,0xc9,0xda,0x51,0xff,0xcf,0xbf,0xd5,0xfc,0x8b,0xa8,0x8d,0x9b,0x3f,0x3b};
  assert(!memcmp(sync+21,expected,32));
  assert(ansl::manualAuthenticated(sync,sizeof(sync),key));
  assert(!ansl::manualAuthenticated(sync,52,key));
  uint8_t g[119];float motion[24]{};
  ansl::ManualAuthorityReceiver r(100,key);
  assert(!r.live(1000));
  grant(g,3,100,1,101000);
  assert(r.receive(g,sizeof(g),1,191,1000,true,motion)==r.Rejected);
  assert(r.receive(g,sizeof(g),254,190,1000,true,motion)==r.Rejected);
  for(unsigned i=0;i<sizeof(g);++i) {
    g[i]^=1;assert(r.receive(g,sizeof(g),254,191,1000,true,motion)==r.Rejected);g[i]^=1;
  }
  g[63+22]^=1;ansl::manualSign(g,sizeof(g),key);
  assert(r.receive(g,sizeof(g),254,191,1000,true,motion)==r.Rejected);
  assert(!r.live(1000));
  grant(g,3,100,1,101000);
  assert(r.receive(g,sizeof(g),254,191,1000,true,motion)==r.Motion && r.live(1000));
  assert(r.receive(g,sizeof(g),254,191,1000,true,motion)==r.Rejected);
  grant(g,4,100,2,201000,3);
  assert(r.receive(g,sizeof(g),254,191,1000,true,motion)==r.Rejected);
  grant(g,4,100,2,201000);
  assert(r.receive(g,sizeof(g),254,191,1000,true,motion)==r.Motion);
  assert(r.live(200999));assert(!r.live(201000));assert(r.epoch(201000)==101);
  grant(g,3,100,3,301000,3);
  assert(r.receive(g,sizeof(g),254,191,201000,true,motion)==r.Rejected);
  grant(g,3,101,3,301000);
  assert(r.receive(g,sizeof(g),254,191,201000,true,motion)==r.Rejected); // old Enable
  grant(g,3,101,3,301000,3,124);
  assert(r.receive(g,sizeof(g),254,191,201000,true,motion)==r.Motion);
  grant(g,5,101,4,301000,4,124);
  assert(r.receive(g,sizeof(g),254,191,201000,true,motion)==r.Rejected);
  grant(g,5,101,4,301000,3,124);
  assert(r.receive(g,sizeof(g),254,191,201000,true,motion)==r.Ended);
  assert(!r.live(201000) && r.epoch(201000)==102);
  grant(g,3,102,5,301000,4,125);
  assert(r.receive(g,sizeof(g),254,191,201000,false,motion)==r.Rejected);
  assert(r.epoch(201000)==103);
  assert(r.receive(g,sizeof(g),254,191,201000,false,motion)==r.Rejected);
  assert(r.epoch(201000)==103); // denied resends cannot continuously rotate epoch
  grant(g,3,103,6,301000,4,125);
  assert(r.receive(g,sizeof(g),254,191,201000,true,motion)==r.Motion);
  r.invalidate(201000);assert(!r.live(201000) && r.epoch(201000)==104);
  ansl::ManualAuthorityReceiver unavailable(0,key);
  grant(g,3,0,1,100000);
  assert(unavailable.receive(g,sizeof(g),254,191,1,true,motion)==r.Rejected);
  ansl::ManualAuthorityReceiver reorderedEnd(200,key);
  grant(g,5,200,2,301000);
  assert(reorderedEnd.receive(g,sizeof(g),254,191,201000,true,motion)==r.Ended);
  grant(g,3,200,1,301000);
  assert(reorderedEnd.receive(g,sizeof(g),254,191,201000,true,motion)==r.Rejected);
  ansl::ManualAuthorityReceiver reorderedRenew(200,key);
  grant(g,4,200,2,301000);
  assert(reorderedRenew.receive(g,sizeof(g),254,191,201000,true,motion)==r.Rejected);
  grant(g,3,200,1,301000);
  assert(reorderedRenew.receive(g,sizeof(g),254,191,201000,true,motion)==r.Rejected);
  // Draining multiple queued samples does not advance the 4 ms controller twice.
  ansl::ManualV2Core core;
  grant(g,3,104,1,301000,5,126);
  for(unsigned i=0;i<24;++i)motion[i]=g[63+i];
  auto out=core.step(motion,0x4d41,true,true,0,true,ansl::RcLink::Off,true,true,false,true,0);
  assert(out.owner && out.heading==0);
  grant(g,4,104,2,301000,5,126);
  for(unsigned i=0;i<24;++i)motion[i]=g[63+i];
  out=core.step(motion,0x4d41,true,true,0,true,ansl::RcLink::Off,true,true,false,true,0);
  assert(out.owner && out.heading==0);
  out=core.step(motion,0x4d41,false,true,0,true,ansl::RcLink::Off,true,true,false,true);
  assert(fabsf(out.heading-.0004f)<1e-7f);
}
