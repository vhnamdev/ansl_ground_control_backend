#pragma once
#include <stddef.h>
#include <stdint.h>
#include <string.h>
#ifndef MAVLINK_HELPER
#define MAVLINK_HELPER static inline
#define ANSL_DEFINED_MAVLINK_HELPER
#endif
#include <mavlink_sha256.h>
#ifdef ANSL_DEFINED_MAVLINK_HELPER
#undef MAVLINK_HELPER
#undef ANSL_DEFINED_MAVLINK_HELPER
#endif

namespace ansl {
static constexpr uint16_t MANUAL_TUNNEL_TYPE = 32768;
static constexpr uint8_t MANUAL_EDGE_SYSTEM = 254, MANUAL_EDGE_COMPONENT = 191;
static constexpr uint8_t MANUAL_SYNC = 1, MANUAL_SYNC_REPLY = 2,
                         MANUAL_BEGIN = 3, MANUAL_RENEW = 4, MANUAL_END = 5,
                         MANUAL_PREPARE = 6;
static constexpr size_t MANUAL_SYNC_BYTES = 53, MANUAL_REPLY_BYTES = 69,
                        MANUAL_GRANT_BYTES = 119;

inline uint64_t manualU64(const uint8_t *p) {
  uint64_t v = 0;
  for (unsigned i = 0; i < 8; ++i)
    v |= uint64_t(p[i]) << (8 * i);
  return v;
}
inline void manualPut64(uint8_t *p, uint64_t v) {
  for (unsigned i = 0; i < 8; ++i)
    p[i] = uint8_t(v >> (8 * i));
}
inline void manualHashFinal(mavlink_sha256_ctx &ctx, uint8_t out[32]) {
  uint8_t firstSix[6];
  mavlink_sha256_final_48(&ctx, firstSix);
  for (unsigned i = 0; i < 32; ++i)
    out[i] = uint8_t(ctx.counter[i / 4] >> (24 - (i % 4) * 8));
}
inline void manualHmac(const uint8_t *data, size_t size,
                       const uint8_t key[32], uint8_t out[32]) {
  uint8_t pad[64], inner[32];
  for (unsigned i = 0; i < 64; ++i)
    pad[i] = (i < 32 ? key[i] : 0) ^ 0x36;
  mavlink_sha256_ctx ctx;
  mavlink_sha256_init(&ctx);
  mavlink_sha256_update(&ctx, pad, sizeof(pad));
  mavlink_sha256_update(&ctx, data, uint32_t(size));
  manualHashFinal(ctx, inner);
  for (unsigned i = 0; i < 64; ++i)
    pad[i] ^= 0x36 ^ 0x5c;
  mavlink_sha256_init(&ctx);
  mavlink_sha256_update(&ctx, pad, sizeof(pad));
  mavlink_sha256_update(&ctx, inner, sizeof(inner));
  manualHashFinal(ctx, out);
}
inline void manualSign(uint8_t *data, size_t size, const uint8_t key[32]) {
  manualHmac(data, size - 32, key, data + size - 32);
}
inline bool manualAuthenticated(const uint8_t *data, size_t size,
                                const uint8_t key[32]) {
  if (size < 5 || memcmp(data, "AMA1", 4))
    return false;
  const size_t expected = data[4] == MANUAL_SYNC ? MANUAL_SYNC_BYTES :
      data[4] == MANUAL_SYNC_REPLY ? MANUAL_REPLY_BYTES :
      data[4] >= MANUAL_BEGIN && data[4] <= MANUAL_PREPARE ? MANUAL_GRANT_BYTES : 0;
  if (size != expected)
    return false;
  uint8_t digest[32], diff = 0;
  manualHmac(data, size - 32, key, digest);
  for (unsigned i = 0; i < 32; ++i)
    diff |= digest[i] ^ data[size - 32 + i];
  return diff == 0;
}
} // namespace ansl
