// PX4/uORB glue. Requires source integration and a firmware build; not flashed.
#include "UGVManualV2.h"
#include <drivers/drv_hrt.h>
#include "ManualAuthorityReceiver.hpp"
#include "ManualAuthorityKey.h"
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>
#include <uORB/topics/ansl_manual_input.h>
#include <uORB/topics/ansl_manual_status.h>
#include <uORB/topics/debug_key_value.h>
#include <uORB/topics/ansl_physical_rc.h>
#include <uORB/topics/input_rc.h>
#include <uORB/uORB.h>

namespace {
ansl::ManualV2Core core;
ansl::RcEvidence rc;
static_assert(sizeof(ANSL_MANUAL_AUTHORITY_KEY) == 32, "authority key must be 32 bytes");
ansl::ManualAuthorityReceiver authority(0, ANSL_MANUAL_AUTHORITY_KEY);
bool authorityInitialized = false;
float motion[24]{};
int packetFd = -1, rcFd = -1, flagsFd = -1;
bool stateOK = false, armed = false;
float heading = 0;
orb_advert_t rcPublisher = nullptr, authorityPublisher = nullptr;
uint64_t publishedEpoch = 0, publishedReady = 0;
uint64_t lastPublish = 0;
ansl::RcLink lastLink = ansl::RcLink::Unknown;
uint64_t bootEpoch() {
  uint64_t value = 0;
  const int fd = open("/dev/urandom", O_RDONLY);
  if (fd < 0)
    return 0;
  size_t done = 0;
  while (done < sizeof(value)) {
    const ssize_t count = read(fd, reinterpret_cast<uint8_t *>(&value) + done,
                               sizeof(value) - done);
    if (count < 0 && errno == EINTR)
      continue;
    if (count <= 0)
      break;
    done += size_t(count);
  }
  close(fd);
  return done == sizeof(value) ? value : 0;
}
} // namespace
void ugv_manual_v2_capture(bool valid, float yaw, bool isArmed) {
  stateOK = valid;
  heading = yaw;
  armed = isArmed;
}
ansl::ManualOut ugv_manual_v2_step(bool otherOwner, bool modeAllowed, bool px4Healthy) {
  if (!authorityInitialized && hrt_absolute_time() >= 1000000) {
    authority = ansl::ManualAuthorityReceiver(bootEpoch(), ANSL_MANUAL_AUTHORITY_KEY);
    authorityInitialized = true;
  }
  if (packetFd < 0)
    packetFd = orb_subscribe(ORB_ID(ansl_manual_input));
  if (rcFd < 0)
    rcFd = orb_subscribe(ORB_ID(input_rc));
  if (flagsFd < 0)
    flagsFd = orb_subscribe(ORB_ID(ansl_physical_rc));
  bool updated = false;
  if (rcFd >= 0 && orb_check(rcFd, &updated) == 0 && updated) {
    input_rc_s r{};
    if (orb_copy(ORB_ID(input_rc), rcFd, &r) == 0) {
      const bool physical =
          r.input_source != input_rc_s::RC_INPUT_SOURCE_UNKNOWN &&
          r.input_source != input_rc_s::RC_INPUT_SOURCE_MAVLINK;
      rc.observe(r.timestamp, r.timestamp_last_signal, physical, r.rc_lost,
                 r.rc_failsafe);
    }
  }
  if (flagsFd >= 0 && orb_check(flagsFd, &updated) == 0 && updated) {
    ansl_physical_rc_s flags{};
    if (orb_copy(ORB_ID(ansl_physical_rc), flagsFd, &flags) == 0)
      rc.observeReceiverWatchdog(flags.timestamp,
                                 !flags.valid);
  }
  const uint64_t now = hrt_absolute_time();
  const auto link = rc.state(now);
  lastLink = link;
  const bool publish = now - lastPublish >= 100000;
  if (publish) {
    debug_key_value_s report{};
    report.timestamp = now;
    const char key[] = "ANSL_RC";
    for (unsigned i = 0; i < sizeof(key); i++)
      report.key[i] = key[i];
    report.value = static_cast<float>(link);
    if (rcPublisher == nullptr)
      rcPublisher = orb_advertise(ORB_ID(debug_key_value), &report);
    else
      orb_publish(ORB_ID(debug_key_value), rcPublisher, &report);
    lastPublish = now;
  }
  const bool preparationAllowed = stateOK && isfinite(heading) &&
                     link == ansl::RcLink::Off && !otherOwner && px4Healthy;
  const bool gates = preparationAllowed && armed && modeAllowed;
  if (!gates) authority.invalidate(now);
  if (!preparationAllowed) authority.invalidateReadiness();
  for (unsigned i = 0; i < 8 && packetFd >= 0 &&
       orb_check(packetFd, &updated) == 0 && updated; ++i) {
    ansl_manual_input_s input{};
    if (orb_copy(ORB_ID(ansl_manual_input), packetFd, &input) != 0)
      break;
    const auto result = authority.receive(input.payload, sizeof(input.payload),
        input.source_system, input.source_component, now, gates, motion, preparationAllowed);
    if (result == ansl::ManualAuthorityReceiver::Motion) {
      // Only an authenticated fresh BEGIN can reset takeover-number history.
      if (input.payload[4] == ansl::MANUAL_BEGIN)
        core = ansl::ManualV2Core{};
      core.step(motion, ansl::ManualV2Core::ARRAY_ID, true, stateOK, heading,
                armed, link, link != ansl::RcLink::Unknown, modeAllowed,
                otherOwner, authority.driving(now), 0.f);
    }
  }
  const auto out = core.step(motion, ansl::ManualV2Core::ARRAY_ID, false,
      stateOK, heading, armed, link, link != ansl::RcLink::Unknown, modeAllowed,
      otherOwner, authority.driving(now));
  if (authority.driving(now) && (!out.owner || !out.enable))
    authority.invalidate(now);
  const uint64_t epoch = authority.epoch(now);
  const uint64_t ready = authority.readyDeadline(now);
  if (publish || epoch != publishedEpoch || ready != publishedReady) {
    ansl_manual_status_s status{};
    status.timestamp = now;
    status.epoch = epoch;
    status.ready_expires_at = ready;
    if (authorityPublisher == nullptr)
      authorityPublisher = orb_advertise(ORB_ID(ansl_manual_status), &status);
    else
      orb_publish(ORB_ID(ansl_manual_status), authorityPublisher, &status);
    publishedEpoch = epoch;
    publishedReady = ready;
  }
  return out;
}
void ugv_manual_v2_terminate() {
  if (packetFd >= 0)
    orb_unsubscribe(packetFd);
  if (rcFd >= 0)
    orb_unsubscribe(rcFd);
  if (flagsFd >= 0)
    orb_unsubscribe(flagsFd);
  if (rcPublisher != nullptr)
    orb_unadvertise(rcPublisher);
  if (authorityPublisher != nullptr)
    orb_unadvertise(authorityPublisher);
  packetFd = rcFd = flagsFd = -1;
  authorityPublisher = nullptr;
  authority = ansl::ManualAuthorityReceiver(0, ANSL_MANUAL_AUTHORITY_KEY);
  authorityInitialized = false;
  publishedEpoch = publishedReady = 0;
  for (float &value : motion)
    value = 0;
  rcPublisher = nullptr;
  core = ansl::ManualV2Core{};
  rc = ansl::RcEvidence{};
  stateOK = armed = false;
  heading = 0;
  lastPublish = 0;
  lastLink = ansl::RcLink::Unknown;
}

bool ugv_manual_v2_rc_on() { return lastLink == ansl::RcLink::On; }
