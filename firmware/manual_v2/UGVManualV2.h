#pragma once
#include "ManualV2Core.hpp"
void ugv_manual_v2_capture(bool stateOK, float heading, bool armed);
ansl::ManualOut ugv_manual_v2_step(bool dockOrMissionOwns,
                                   bool px4ManualOrHold, bool px4Healthy = true);
void ugv_manual_v2_terminate();

bool ugv_manual_v2_rc_on();
