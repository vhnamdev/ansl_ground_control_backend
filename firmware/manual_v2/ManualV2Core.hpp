// Manual nominal-input receiver. Kept separate from legacy Mission/Dock frames.
// The caller runs this at the controller's 4 ms tick, before unchanged CA.
#pragma once
#include <math.h>
#include <stdint.h>
#include <string.h>

namespace ansl {
enum class RcLink : uint8_t { Unknown = 0, Off = 1, On = 2 };
struct ManualOut {
  float speed, heading;
  bool owner, enable;
};

class ManualV2Core {
public:
  static constexpr uint16_t ARRAY_ID = 0x4d41;
  static constexpr float TS = .004f, TIMEOUT = .30f;
  static bool validPacket(const float *data, uint16_t takeover) {
    Packet p{};
    return decode(data, p) && p.id == takeover;
  }
  static bool neutralPacket(const float *data, uint16_t takeover) {
    Packet packet{};
    return decode(data, packet) && packet.id == takeover && packet.speed <= 0.f && packet.yaw >= 0.f && packet.yaw <= 0.f;
  }
  ManualOut step(const float *data, uint16_t arrayId, bool isNew, bool stateOK,
                 float heading, bool armed, RcLink rc, bool rcEvidenceFresh,
                 bool px4ManualOrHold, bool dockOrMissionOwns,
                 bool webAuthorityGranted, float dt = TS) {
    age_ += dt;
    if (!isfinite(heading))
      stateOK = false;
    // RC absence is link evidence, never permission to move. The caller
    // must independently verify a current Web authority grant.
    const bool allowed = webAuthorityGranted && armed && stateOK && rcEvidenceFresh &&
                         rc == RcLink::Off && px4ManualOrHold &&
                         !dockOrMissionOwns;
    Packet p{};
    const bool packet = isNew && arrayId == ARRAY_ID && decode(data, p);
    if (!allowed) {
      if (owner_)
        close();
      // Flush even packets denied during RC ownership; turning RC off must not
      // make an in-flight old takeover become a new keyboard session.
      if (packet)
        rememberClosed(p.id);
      return {0.f, stateOK ? wrap(heading) : 0.f, false, false};
    }
    if (packet) {
      bool same = owner_ && p.id == activeId_;
      if (same && !newerSeq(p.seq, lastSeq_))
        return output(stateOK, heading, dt);
      if ((p.flags & 4U) != 0U) {
        if (same)
          close();
        else
          rememberClosed(p.id);
        return output(stateOK, heading, dt);
      }
      // Terminal packets may arrive before the first takeover. Tombstone the
      // session so a delayed drive cannot resurrect it.
      if (!same && ((p.flags & 16U) != 0U || p.fsm == 5 || p.fsm == 6)) {
        rememberClosed(p.id);
        return output(stateOK, heading, dt);
      }
      const bool takeover = (p.flags & 3U) == 3U && (p.flags & 8U) != 0U &&
                            p.fsm == 2 && (p.flags & 16U) == 0U;
      if ((!owner_ || terminal_) && takeover &&
          (!haveClosed_ || newer(p.id, closedId_)) &&
          (!owner_ || newer(p.id, activeId_))) {
        if (owner_)
          close();
        owner_ = true;
        terminal_ = false;
        activeId_ = p.id;
        lastSeq_ = p.seq;
        heading_ = wrap(heading);
        same = true;
      }
      if (same) {
        lastSeq_ = p.seq;
        age_ = p.age;
        if ((p.flags & 16U) != 0U || p.fsm == 5 || p.fsm == 6) {
          terminal_ = true;
          speed_ = yaw_ = 0;
        } else if (!terminal_ && (p.flags & 9U) == 9U && p.fsm == 2) {
          speed_ = p.speed;
          yaw_ = p.yaw;
        } else {
          terminal_ = true;
          speed_ = yaw_ = 0;
        }
      }
    }
    return output(stateOK, heading, dt);
  }

private:
  struct Packet {
    float speed, yaw, age;
    uint16_t id;
    uint8_t seq, fsm, flags;
  };
  bool owner_{false}, terminal_{false}, haveClosed_{false};
  uint16_t activeId_{0}, closedId_{0};
  uint8_t lastSeq_{0};
  float speed_{0}, yaw_{0}, age_{1000}, heading_{0};
  static bool newer(uint16_t a, uint16_t b) {
    const uint16_t d = uint16_t(a - b);
    return d != 0 && d < 32768;
  }
  static bool newerSeq(uint8_t a, uint8_t b) {
    const uint8_t d = uint8_t(a - b);
    return d != 0 && d < 128;
  }
  static float wrap(float x) { return atan2f(sinf(x), cosf(x)); }
  static uint16_t u16(const uint8_t *p) {
    return uint16_t(p[0]) | uint16_t(p[1]) << 8;
  }
  static float f32(const uint8_t *p) {
    uint32_t u = uint32_t(p[0]) | uint32_t(p[1]) << 8 | uint32_t(p[2]) << 16 |
                 uint32_t(p[3]) << 24;
    float v;
    memcpy(&v, &u, 4);
    return v;
  }
  static bool decode(const float *data, Packet &p) {
    uint8_t b[24];
    for (int i = 0; i < 24; i++) {
      if (!isfinite(data[i]) || data[i] < 0 || data[i] > 255 ||
          fabsf(data[i] - roundf(data[i])) > 1e-6f)
        return false;
      b[i] = uint8_t(data[i]);
    }
    if (b[0] != 0xaa || b[1] != 0x55 || b[2] != 2 || b[16] != 1 || b[19] != 0 ||
        (b[18] & 224U) != 0U || b[17] > 6)
      return false;
    uint16_t crc = 0xffff;
    for (int i = 0; i < 22; i++) {
      crc ^= uint16_t(b[i]) << 8;
      for (int k = 0; k < 8; k++)
        crc = (crc & 0x8000U) ? uint16_t((crc << 1) ^ 0x1021)
                              : uint16_t(crc << 1);
    }
    if (crc != u16(b + 22))
      return false;
    p = {f32(b + 4), f32(b + 8), f32(b + 12), u16(b + 20), b[3], b[17], b[18]};
    return p.id != 0 && isfinite(p.speed) && p.speed >= 0 && p.speed <= .25f &&
           isfinite(p.yaw) && fabsf(p.yaw) <= .3f &&
           fabsf(p.yaw) <= p.speed / .86f + 1e-6f && isfinite(p.age) &&
           p.age >= 0 && p.age <= TIMEOUT;
  }
  void rememberClosed(uint16_t id) {
    if (!haveClosed_ || newer(id, closedId_)) {
      closedId_ = id;
      haveClosed_ = true;
    }
  }
  void close() {
    if (owner_)
      rememberClosed(activeId_);
    owner_ = false;
    terminal_ = true;
    speed_ = yaw_ = 0;
  }
  ManualOut output(bool stateOK, float heading, float dt) {
    if (!owner_)
      return {0.f, stateOK ? wrap(heading) : 0.f, false, false};
    if (age_ > TIMEOUT || !stateOK) {
      terminal_ = true;
      speed_ = yaw_ = 0;
    }
    if (terminal_) {
      heading_ = stateOK ? wrap(heading) : 0.f;
      return {0.f, heading_, true, false};
    }
    heading_ = wrap(heading_ + yaw_ * dt);
    return {speed_, heading_, true, true};
  }
};

// Evidence is computed beside the physical input_rc receiver, never from
// missing telemetry or centered channels in the GCS. Loss/failsafe is explicit.
class RcEvidence {
public:
  void observe(uint64_t timestamp, uint64_t lastSignal, bool physical,
               bool lost, bool failsafe) {
    if (!physical || timestamp <= sample_)
      return;
    sample_ = timestamp;
    lastSignal_ = lastSignal;
    seen_ = true;
    lost_ = lost || failsafe;
  }
  void observeReceiverWatchdog(uint64_t timestamp, bool signalLost) {
    if (timestamp > watchdogAt_) {
      watchdogAt_ = timestamp;
      watchdogLost_ = signalLost;
    }
  }
  RcLink state(uint64_t now) const {
    const bool watchdogFresh =
        watchdogAt_ != 0 && now >= watchdogAt_ && now - watchdogAt_ < 500000;
    const bool receiverFresh =
        seen_ && now >= sample_ && now - sample_ < 500000;
    if (seen_ && (now < sample_ || now < lastSignal_))
      return RcLink::Unknown;
    if (receiverFresh) {
      if (lost_)
        return RcLink::Off;
      if (lastSignal_ != 0 && now - lastSignal_ <= 300000)
        return RcLink::On;
      if (lastSignal_ != 0)
        return RcLink::Off;
    }
    if (watchdogFresh && watchdogLost_)
      return RcLink::Off;
    return RcLink::Unknown;
  }

private:
  uint64_t sample_{0}, lastSignal_{0}, watchdogAt_{0};
  bool seen_{false}, lost_{true}, watchdogLost_{false};
};
} // namespace ansl
