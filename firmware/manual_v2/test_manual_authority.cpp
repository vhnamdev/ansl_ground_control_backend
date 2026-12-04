#include "ManualAuthorityProvider.hpp"
#include <cassert>
#include <cstdio>
#include <limits>

static ansl::ManualAuthorityGrant grant(uint64_t epoch = 42) {
  ansl::ManualAuthorityGrant g{};
  g.epoch = epoch;
  g.sequence = 1;
  g.expiresAt = 1250000;
  g.lease[0] = 1;
  g.input[0] = 2;
  g.takeover = 123;
  g.begin = true;
  return g;
}
int main() {
  using ansl::ManualAuthorityProvider;
  const uint64_t now = 1000000;
  ManualAuthorityProvider p(42);
  auto g = grant();
  assert(!p.allows(123, now)); // RC absence and motion alone supply no grant.
  assert(p.receive(g, now));
  assert(p.allows(123, now) && !p.allows(124, now));
  assert(!p.receive(g, now + 1)); // Duplicate BEGIN cannot refresh authority.
  g.begin = false;
  g.sequence = 2;
  g.expiresAt = now + 300000;
  assert(p.receive(g, now + 100000));
  assert(!p.receive(g, now + 100001)); // Reordered/duplicate RENEW.
  assert(!p.allows(123, now + 300000)); // Exact expiry is terminal.
  assert(!p.receive(g, now + 300000));
  g = grant(p.epoch(now + 300000));
  g.expiresAt = now + 500000;
  assert(!p.receive(g, now + 300000)); // Fresh epoch cannot reuse old Enable.
  g.input[0] = 3;
  assert(p.receive(g, now + 300000));
  p.invalidate(); // Same path for revoke, RC, STOP, mode loss and lifecycle.
  assert(!p.allows(123, now + 300001));
  assert(!p.receive(g, now + 300001)); // Delayed BEGIN after invalidation.
  g.begin = false;
  ++g.sequence;
  assert(!p.receive(g, now + 300001));

  for (int reason = 0; reason < 8; ++reason) {
    ManualAuthorityProvider q(42);
    auto bad = grant();
    switch (reason) {
    case 0: bad.epoch = 41; break;
    case 1: bad.sequence = 0; break;
    case 2: bad.expiresAt = now; break;
    case 3: bad.expiresAt = now + 250001; break;
    case 4: bad.lease[0] = 0; break;
    case 5: bad.input[0] = 0; break;
    case 6: bad.takeover = 0; break;
    case 7: bad.begin = false; break;
    }
    assert(!q.receive(bad, now));
    assert(!q.allows(123, now));
  }
  for (int field = 0; field < 3; ++field) {
    ManualAuthorityProvider q(42);
    auto renew = grant();
    assert(q.receive(renew, now));
    renew.begin = false;
    renew.sequence = 2;
    renew.expiresAt = now + 350000;
    if (field == 0) ++renew.lease[0];
    if (field == 1) ++renew.input[0];
    if (field == 2) ++renew.takeover;
    assert(!q.receive(renew, now + 100000));
    assert(!q.allows(123, now + 250000)); // Invalid renewal did not extend TTL.
  }
  ManualAuthorityProvider backwards(42);
  assert(backwards.receive(grant(), now));
  assert(!backwards.allows(123, now - 1));
  ManualAuthorityProvider unavailable(0);
  assert(!unavailable.receive(grant(0), now));
  ManualAuthorityProvider exhausted(std::numeric_limits<uint64_t>::max());
  exhausted.invalidate();
  assert(!exhausted.receive(grant(0), now));
  std::puts("Manual authority provider: all checks passed (host only)");
}
