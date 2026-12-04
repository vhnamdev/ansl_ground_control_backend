#pragma once
#include <stdint.h>
#include <string.h>

namespace ansl {
// Verified Edge grant, after transport/source validation and conversion to the
// receiver's monotonic clock. IDs identify the existing lease and a fresh Enable.
struct ManualAuthorityGrant {
  uint64_t epoch, sequence, expiresAt;
  uint8_t lease[16], input[16];
  uint16_t takeover;
  bool begin;
};

class ManualAuthorityProvider {
public:
  static constexpr uint64_t MAX_VALID_US = 250000;
  // A nonzero boot-unique epoch must come from the target integration.
  explicit ManualAuthorityProvider(uint64_t bootEpoch) : epoch_(bootEpoch) {}

  uint64_t epoch(uint64_t now) {
    poll(now);
    return epoch_;
  }
  bool receive(const ManualAuthorityGrant &g, uint64_t now) {
    poll(now);
    if (!epoch_ || g.epoch != epoch_ || !g.sequence ||
        g.sequence <= sequence_ || !g.takeover || empty(g.lease) ||
        empty(g.input) || g.expiresAt <= now ||
        g.expiresAt - now > MAX_VALID_US)
      return false;
    if (active_) {
      if (g.begin || g.takeover != grant_.takeover ||
          memcmp(g.lease, grant_.lease, 16) ||
          memcmp(g.input, grant_.input, 16))
        return false;
    } else if (!g.begin || (haveInput_ && !memcmp(g.input, grant_.input, 16))) {
      return false;
    }
    grant_ = g;
    sequence_ = g.sequence;
    active_ = haveInput_ = true;
    return true;
  }
  bool allows(uint16_t takeover, uint64_t now) {
    poll(now);
    return active_ && takeover == grant_.takeover;
  }
  // RC takeover/unknown, mode/arming loss, lease revoke, STOP and shutdown all
  // retire the epoch, so delayed BEGIN/RENEW cannot reopen the closed session.
  void invalidate() {
    active_ = false;
    sequence_ = 0;
    if (epoch_)
      ++epoch_; // Overflow locks the provider closed rather than reusing an epoch.
  }

private:
  uint64_t epoch_, sequence_{0}, lastNow_{0};
  bool active_{false}, haveInput_{false};
  ManualAuthorityGrant grant_{};
  static bool empty(const uint8_t *id) {
    for (unsigned i = 0; i < 16; ++i)
      if (id[i])
        return false;
    return true;
  }
  void poll(uint64_t now) {
    if (now < lastNow_ || (active_ && now >= grant_.expiresAt))
      invalidate();
    lastNow_ = now;
  }
};
} // namespace ansl
