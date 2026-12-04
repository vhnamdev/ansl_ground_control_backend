#pragma once
#include "ManualAuthorityProvider.hpp"
#include "ManualAuthorityWire.hpp"
#include "ManualV2Core.hpp"

namespace ansl {
// The transport checks target/source; this repeats source/HMAC before consumption.
class ManualAuthorityReceiver {
public:
  enum Result { Rejected, Motion, Ended, Prepared };
  ManualAuthorityReceiver(uint64_t epoch, const uint8_t key[32])
      : provider_(epoch), key_(key) {}
  uint64_t epoch(uint64_t now) { return provider_.epoch(now); }
  bool live(uint64_t now) { return provider_.allows(grant_.takeover, now); }

  uint64_t deadline(uint64_t now) { return live(now) ? grant_.expiresAt : 0; }
  bool driving(uint64_t now) { return live(now); }
  uint64_t readyDeadline(uint64_t now) {
    const uint64_t drive = deadline(now);
    return ready_.expiresAt > now && ready_.expiresAt > drive ? ready_.expiresAt : drive;
  }
  void invalidateReadiness() { ready_.expiresAt = 0; }
  uint16_t takeover() const { return grant_.takeover; }
  void invalidate(uint64_t now) {
    if (live(now))
      provider_.invalidate();
  }
  Result receive(const uint8_t *data, size_t size, uint8_t system,
                 uint8_t component, uint64_t now, bool gates, float motion[24], bool preparationAllowed = false) {
    if (system != MANUAL_EDGE_SYSTEM || component != MANUAL_EDGE_COMPONENT ||
        !manualAuthenticated(data, size, key_) || size != MANUAL_GRANT_BYTES)
      return Rejected;
    ManualAuthorityGrant g{};
    g.epoch = manualU64(data + 5);
    g.sequence = manualU64(data + 13);
    g.expiresAt = manualU64(data + 21);
    memcpy(g.lease, data + 29, 16);
    memcpy(g.input, data + 45, 16);
    g.takeover = uint16_t(data[61]) | uint16_t(data[62]) << 8;
    const bool preparation = data[4] == MANUAL_PREPARE;
    g.begin = data[4] == MANUAL_BEGIN;
    const uint8_t empty[16]{};
    if (!g.epoch || g.epoch != epoch(now) || !g.sequence || !g.takeover ||
        !memcmp(g.lease, empty, 16) || !memcmp(g.input, empty, 16))
      return Rejected;
    for (unsigned i = 0; i < 24; ++i)
      motion[i] = data[63 + i];
    if (!ManualV2Core::validPacket(motion, g.takeover))
      return Rejected;
    const uint8_t fsm = data[80], flags = data[81];
    const bool terminal = (flags & (4U | 16U)) != 0U || fsm == 5 || fsm == 6;
    if (data[4] == MANUAL_END) {
      if (!terminal)
        return Rejected;
      if (live(now) && (g.sequence <= grant_.sequence ||
          g.takeover != grant_.takeover || memcmp(g.lease, grant_.lease, 16) ||
          memcmp(g.input, grant_.input, 16)))
        return Rejected;
      // END may overtake BEGIN in the queue/network; retire that epoch too.
      provider_.invalidate();
      return Ended;
    }
    if (terminal || fsm != 2 || (flags & 9U) != 9U ||
        (g.begin && (flags & 2U) == 0U))
      return Rejected;
    if (!preparation && !g.begin && !live(now)) {
      provider_.invalidate();
      return Rejected;
    }
    if (preparation) {
      // Presence of a neutral authenticated controller is separate from drive authority.
      if (!ManualV2Core::neutralPacket(motion, g.takeover)) return Rejected;
      if (!preparationAllowed || g.expiresAt <= now || g.expiresAt - now > 250000)
        return Rejected;
      if (!memcmp(g.input, ready_.input, 16) && g.sequence <= ready_.sequence)
        return Rejected;
      ready_ = g;
      return Prepared;
    }
    if (!gates) {
      provider_.invalidate();
      return Rejected;
    }
    if (!provider_.receive(g, now))
      return Rejected;
    grant_ = g;
    return Motion;
  }
private:
  ManualAuthorityProvider provider_;
  const uint8_t *key_;
  ManualAuthorityGrant grant_{};
  ManualAuthorityGrant ready_{};
};
} // namespace ansl
