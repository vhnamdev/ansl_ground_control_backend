#include "ManualV2Core.hpp"
#include <array>
#include <cassert>
#include <cstdio>
#include <limits>

using Frame = std::array<float, 58>;
static Frame frame(uint16_t id, uint8_t seq = 0, float speed = .2f,
                   float yaw = -.1f, uint8_t flags = 11, uint8_t fsm = 2,
                   float age = .054f) {
  uint8_t b[24] = {0xaa, 0x55, 2, seq};
  auto f = [&](int i, float v) {
    uint32_t u;
    memcpy(&u, &v, 4);
    for (int n = 0; n < 4; n++)
      b[i + n] = uint8_t(u >> (n * 8));
  };
  f(4, speed);
  f(8, yaw);
  f(12, age);
  b[16] = 1;
  b[17] = fsm;
  b[18] = flags;
  b[20] = uint8_t(id);
  b[21] = uint8_t(id >> 8);
  uint16_t crc = 0xffff;
  for (int i = 0; i < 22; i++) {
    crc ^= uint16_t(b[i]) << 8;
    for (int n = 0; n < 8; n++)
      crc = crc & 0x8000 ? uint16_t((crc << 1) ^ 0x1021) : uint16_t(crc << 1);
  }
  b[22] = uint8_t(crc);
  b[23] = uint8_t(crc >> 8);
  Frame p{};
  for (int i = 0; i < 24; i++)
    p[i] = b[i];
  return p;
}
static ansl::ManualOut step(ansl::ManualV2Core &c, const Frame &p,
                            bool isNew = true,
                            ansl::RcLink rc = ansl::RcLink::Off,
                            bool fresh = true, bool armed = true,
                            bool mode = true, bool other = false,
                            bool grant = true) {
  return c.step(p.data(), 0x4d41, isNew, true, 0, armed, rc, fresh, mode,
                other, grant);
}
int main() {
  {
    // Golden is independently encoded with Python struct + crc_hqx.
    const unsigned char golden[] = {
        0xaa, 0x55, 0x02, 0x07, 0xcd, 0xcc, 0x4c, 0x3e, 0xcd, 0xcc, 0xcc, 0xbd,
        0x1b, 0x2f, 0x5d, 0x3d, 0x01, 0x02, 0x0b, 0x00, 0x7b, 0x00, 0x89, 0x5b};
    Frame p{};
    for (int i = 0; i < 24; i++)
      p[i] = golden[i];
    ansl::ManualV2Core c;
    auto o = step(c, p);
    assert(o.owner && o.enable && o.speed == .2f && o.heading < 0);
  }
  {
    ansl::ManualV2Core c;
    auto p = frame(10);
    assert(step(c, p).enable);
    auto stop = frame(10, 1, 0, 0, 17, 6);
    auto o = step(c, stop);
    assert(o.owner && !o.enable && o.speed == 0);
    assert(!step(c, p).enable); // reordered drive cannot undo terminal STOP
    p = frame(10, 2);
    assert(!step(c, p).enable); // even newer same-ID drive stays stopped
    p = frame(11);
    assert(step(c, p).enable); // explicit newer takeover permits new session
    assert(!step(c, p, true, ansl::RcLink::On).enable);
    assert(!step(c, p)
                .enable); // switching transmitter off never replays old input
    p = frame(12);
    assert(step(c, p).enable);
  }
  {
    ansl::ManualV2Core c;
    auto p = frame(20);
    assert(step(c, p).enable);
    ansl::ManualOut o{};
    for (int i = 0; i < 100; i++)
      o = step(c, p, true); // duplicate sequence must not refresh TTL
    assert(o.owner && !o.enable && o.speed == 0);
  }
  for (int reason = 0; reason < 5; reason++) {
    ansl::ManualV2Core c;
    auto p = frame(30);
    auto o = step(c, p, true,
                  reason == 0   ? ansl::RcLink::On
                  : reason == 1 ? ansl::RcLink::Unknown
                                : ansl::RcLink::Off,
                  reason != 2, reason != 3, reason != 4);
    assert(!o.owner && !o.enable && o.speed == 0);
  }
  {
    ansl::ManualV2Core c;
    auto p = frame(40);
    assert(!step(c, p, true, ansl::RcLink::Off, true, true, true, true).owner);
  }
  for (auto p :
       {frame(1, 0, -.1f, 0), frame(1, 0, 0, .1f), frame(1, 0, .1f, .3f),
        frame(1, 0, .26f, 0), frame(1, 0, .1f, 0, 11, 2, .31f)}) {
    ansl::ManualV2Core c;
    assert(!step(c, p).owner);
  }
  {
    auto p = frame(2);
    p[22] += 1;
    ansl::ManualV2Core c;
    assert(!step(c, p).owner);
    p = frame(2);
    p[4] = std::numeric_limits<float>::quiet_NaN();
    assert(!step(c, p).owner);
    p = frame(2);
    assert(!c.step(p.data(), 0x4d56, true, true, 0, true, ansl::RcLink::Off,
                   true, true, false, true)
                .owner);
  }
  {
    ansl::RcEvidence rc;
    assert(rc.state(1000000) == ansl::RcLink::Unknown);
    rc.observeReceiverWatchdog(1000000, true);
    assert(rc.state(1000000) == ansl::RcLink::Off);
    rc.observe(1000100, 1000100, true, false, false);
    assert(rc.state(1000200) == ansl::RcLink::On);
    rc.observeReceiverWatchdog(1000300, true);
    assert(
        rc.state(1000400) ==
        ansl::RcLink::On); // generic loss cannot override fresh physical link
    assert(rc.state(1400000) == ansl::RcLink::Off);
    rc.observe(1500000, 1499900, true, false, true);
    assert(rc.state(1500000) == ansl::RcLink::Off);
    rc.observe(1600000, 1600000, false, false, false);
    assert(rc.state(1600000) ==
           ansl::RcLink::Off); // MAVLink input is not physical RC
  }
  {
    ansl::RcEvidence rc;
    rc.observe(1000000, 1000000, true, false, true);
    assert(rc.state(1600000) == ansl::RcLink::Unknown);
    rc.observe(2000000, 2000000, true, false, false);
    assert(rc.state(2600000) == ansl::RcLink::Unknown);
    rc.observeReceiverWatchdog(2700000, true);
    assert(rc.state(2700000) == ansl::RcLink::Off);
    assert(rc.state(3300000) == ansl::RcLink::Unknown);
  }
  {
    ansl::ManualV2Core c;
    assert(!step(c, frame(200, 1, 0, 0, 4, 6)).enable);
    assert(!step(c, frame(200, 0)).enable);
    assert(!step(c, frame(200, 2)).enable);
    assert(step(c, frame(201)).enable);
  }
  {
    ansl::ManualV2Core c;
    assert(!step(c, frame(300, 1, 0, 0, 17, 6)).enable);
    assert(!step(c, frame(300, 0)).enable);
    assert(step(c, frame(301)).enable);
  }
  {
    ansl::ManualV2Core c;
    assert(step(c, frame(400)).enable);
    // A terminal packet for a newer session must not be forgotten when
    // the current older session is subsequently released.
    assert(step(c, frame(402, 1, 0, 0, 4, 6)).enable);
    assert(!step(c, frame(400, 1, 0, 0, 4, 6)).enable);
    assert(!step(c, frame(401)).enable);
    assert(!step(c, frame(402)).enable);
    assert(step(c, frame(403)).enable);
  }
  {
    ansl::ManualV2Core c;
    assert(!step(c, frame(65535, 1, 0, 0, 4, 6)).enable);
    assert(!step(c, frame(65535)).enable);
    assert(step(c, frame(1)).enable);
  }
  {
    // RC loss is evidence of absence, not an independent authority grant.
    ansl::RcEvidence rc;
    rc.observe(1000000, 1000000, true, false, false);
    assert(rc.state(1000000) == ansl::RcLink::On);
    rc.observe(1100000, 1000000, true, true, false);
    assert(rc.state(1100000) == ansl::RcLink::Off);
    ansl::ManualV2Core c;
    assert(!step(c, frame(500), true, rc.state(1100000), true, true,
                 true, false, false).enable);
    // A synthetic independent grant must not revive a previously denied ID.
    assert(!step(c, frame(500)).enable);
    assert(step(c, frame(501)).enable);
    // Revoking the grant closes the current session even without a new packet.
    auto out = step(c, frame(501), false, ansl::RcLink::Off, true, true,
                    true, false, false);
    assert(!out.owner && !out.enable && out.speed == 0);
    assert(!step(c, frame(501, 1)).enable);
    assert(step(c, frame(502)).enable);
    assert(!step(c, frame(502), false, ansl::RcLink::On).enable);
    assert(!step(c, frame(503), true, ansl::RcLink::Off, true, true,
                 true, false, false).enable);
    assert(!step(c, frame(503)).enable);
    assert(step(c, frame(504)).enable);
  }
  {
    // A watchdog reporting loss at startup also cannot authorize motion.
    ansl::RcEvidence rc;
    rc.observeReceiverWatchdog(1000000, true);
    ansl::ManualV2Core c;
    auto out = step(c, frame(600), true, rc.state(1000000), true, true,
                    true, false, false);
    assert(!out.owner && !out.enable && out.speed == 0);
  }
  std::puts("Manual V2 independent authority gate: all checks passed");
  std::puts("Manual V2 replay regressions: all checks passed");
  std::puts("Manual V2 receiver/RC evidence: all checks passed");
}
