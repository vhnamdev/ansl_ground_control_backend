#pragma once
#include <uORB/topics/ansl_manual_status.h>
#include <uORB/topics/manual_control_setpoint.h>

// Neutral control-source readiness only. Motion remains in the authenticated
// receiver -> nominal input -> CA path; no switch/arming gesture is synthesized.
inline manual_control_setpoint_s anslNeutralInput(const ansl_manual_status_s &status,
                                                 uint64_t now) {
  manual_control_setpoint_s input{};
  input.timestamp = input.timestamp_sample = now;
  input.data_source = manual_control_setpoint_s::SOURCE_ANSL_WEB;
  input.throttle = -1.f;
  input.ansl_expires_at = status.ready_expires_at;
  input.valid = status.epoch && status.timestamp && now >= status.timestamp &&
                now - status.timestamp < 250000 && status.ready_expires_at > now &&
                status.ready_expires_at - now <= 250000;
  return input;
}
