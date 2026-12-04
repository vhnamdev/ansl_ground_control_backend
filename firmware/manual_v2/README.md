# Current continuation — authenticated Manual candidate (2026-11-26)

Full target build PASS, not flashed/deployed. [Current candidate report](../../docs/reports/2026-11-26-manual-authority-candidate.md) supersedes historical source/build limitations below. Manual grants now use authenticated TUNNEL, queued uORB, captured receiver epoch and original deadlines. Raw debug arrays cannot grant Manual authority. Valid Web Manual uses RC OFF/native MANUAL and a fresh input Enable; CH5/PWM/CA behavior for physical RC is preserved. Normal Web ARM/DISARM uses existing PX4 checks and a distinct authenticated neutral manual-source readiness path; readiness never grants movement.

Integration order on an isolated reviewed PX4 copy: provision the private matching ManualAuthorityKey.h; copy all production Manual*.hpp and UGVManualV2.cpp/h; run integrate_generated.py, integrate_transport.py and integrate_manual_input.py (dry-run first; --write required). Enable the documented NuttX crypto-pool/urandom prerequisites. Do not reapply over an already patched target; preserve backups and unknown changes. Candidate/source/secret paths and hashes are in the report. Runtime entropy, RC, arming, CA and output/stop acceptance remain pending.

Reproducible checks: test_manual_v2.cpp, test_manual_authority.cpp, test_manual_transport.cpp; Python test_px4_glue.py, test_integration.py, test_transport_integration.py, test_manual_input.py and test_authority_e2e.py. Host checks do not replace a full target build or field evidence. The selector integration test uses the preserved actual PX4 source snapshot in /tmp; restore that snapshot before running on another machine.

---

# Manual control source correction

Status: **source/test preparation; NOT_FLASHED / NOT_DEPLOYED**. This replaces the earlier incorrect requirement to select RC Mission before keyboard input. The user approved firmware source changes and tests only.

Latest M1-01B checkpoint: [provider and integration gaps](../../docs/reports/2026-11-26-m1-01b-authority-provider.md). `ManualAuthorityProvider.hpp` is a host-tested grant state machine, **not a connected grant receiver**. `UGVManualV2.cpp` still supplies `false` to the independent authority gate. The owner selected the existing Control Lease + MANUAL + a fresh explicit Enable as the authority source. A grant must also bind the lease, input session, takeover, sequence and receiver epoch/deadline. Motion or RC loss alone cannot create it. The verified generated C++/PX4 copy is on Windows WSL at `/home/simulinkpx4user/ansl-manual-build-20261126/px4-target`; original Simulink inputs need not be regenerated to begin source integration.

## Binding behavior

- Web selection of MANUAL, MISSION and AI does not depend on RC power, channel positions or RC telemetry.
- MANUAL uses physical RC when its link is on. Keyboard/gamepad/pointer are blocked while RC is on.
- With explicit current RC-off evidence, MANUAL can use the leased remote input. Unknown RC state does not masquerade as off.
- MISSION is native waypoint execution, not the permission gate for manual input. AI remains a distinct selected mode; this patch does not implement an AI executor.
- Web selection does not arm the vehicle. Selecting Manual prepares actual PX4 MANUAL explicitly; pending native transitions are cancelled and stopped first.

## New input and evidence

`ManualV2Core.hpp` accepts a separate DEBUG_FLOAT_ARRAY: array ID `0x4d41`, name `MANV2`, source byte **1**. The legacy Mission frame ID/source are unchanged and are never used for keyboard input by the new `manual-v2` Edge profile. The 24-byte layout/CRC is otherwise the documented nominal velocity layout. Unknown/old receivers reject the new array, so installation requires a coordinated firmware/Edge contract update.

Forward-only limits remain 0.25 m/s, 0.3 rad/s and radius 0.86 m. Heading/yaw on this wire is right-positive; Edge negates FLU yaw once. Receiver freshness is bounded by packet age plus local model ticks. Terminal stops and expiry latch; duplicate/reordered same-ID packets cannot undo STOP or renew freshness. A new intentional input session uses a newer takeover ID.

`UGVManualV2.cpp` observes physical `input_rc` source, last valid signal, loss/failsafe and the local PX4 receiver watchdog. A fresh physical input takes precedence over generic watchdog loss. It publishes `ANSL_RC` through debug_key_value → NAMED_VALUE_FLOAT: **0 unknown / 1 off / 2 on**. This represents receiver link evidence, not an inference from centered channels or missing network packets. An unpaired/unobservable transmitter's physical power cannot be determined remotely.

Old firmware never produces this proof and remains unknown. The Edge requests the status stream at 10 Hz once per connection, uses a 1-second evidence timeout, and publishes typed RcLinkState. Firmware itself rejects/preempts remote input locally on RC on/unknown; safety does not depend on waiting for backend/UI telemetry. RC loss alone never restarts a held keyboard command: input must be deliberately enabled again.

## Source integration

The available original uploaded model is `UGV_experiment_for_systemID_260402_CA_NUC_DOCK_V2_DEV.slx`. It is preserved unchanged. MATLAB/Simulink is not installed in this workspace, and the full currently generated controller source/build was not found locally; the historical Mission V2 patch provides the reviewed integration boundaries.

1. Generate the controller from the authoritative model with its established toolchain. Preserve existing local controller, Dock and CA sources.
2. Copy `ManualV2Core.hpp`, `UGVManualV2.h`, and `UGVManualV2.cpp` into the generated PX4 module source directory.
3. Dry-run `integrate_generated.py <generated.cpp> --cmake <CMakeLists.txt>`. It rejects unknown layouts and double integration. Use `--write` only on the intended source copy; it saves original source/CMake backups.
4. The patch captures state/arming, inserts nominal manual input **before unchanged NUC CA**, preserves Dock/legacy ownership checks and enables the manual controller without the old radio-Mission switch. Native AUTO.MISSION is no longer gated by the outer RC switch. RC on in actual MANUAL prevents autonomous/remote controller enable; the existing physical manual path remains outside it.
5. Compile the **complete** target firmware and check its PX4/uORB integration with the real generated model. The host tests below do not replace that build. Keep normal arming, local failsafes, mode freshness and CA. No PX4 parameter bypass is included.
6. Only after a separately approved installation/flash, enable the matching `manual-v2` Edge profile and deploy the matching backend contract/NATS subscription permission. Do not enable it on the installed legacy Mission receiver and claim motion readiness.

The generated-source patch is validated against the preserved integration shape and a compilable fixture, not a regenerated full model. Complete firmware build, actuator routing/RC behavior, compatibility with its current PX4 revision, normal no-GPS arming prerequisites, and physical behavior remain **UNVERIFIED**. Do not flash an unbuilt or unreviewed artifact.

## Offline verification

```bash
g++ -std=c++14 -Wall -Wextra -Werror -pedantic \
  -fsanitize=address,undefined -fno-omit-frame-pointer \
  firmware/manual_v2/test_manual_v2.cpp -o /tmp/ansl-manual-v2-core-test
/tmp/ansl-manual-v2-core-test
python firmware/manual_v2/test_integration.py

g++ -std=c++14 -Wall -Wextra -Werror -pedantic \
  -fsanitize=address,undefined -fno-omit-frame-pointer \
  firmware/manual_v2/test_manual_authority.cpp -o /tmp/ansl-m1-authority-provider-test
/tmp/ansl-m1-authority-provider-test
```

Coverage includes RC off/on/unknown, receiver watchdog evidence, no RC-channel inference, CRC/limits, wrong frame/source, disarm, other ownership, expiry, duplicate/reordered commands, terminal stop, new takeover and generated control-gate integration. These are offline source tests; they do not certify the vehicle or a full simulator E2E.

## Newly supplied artifacts (2026-11-26)

The owner also supplied the model under `/home/ansl/Downloads/` and `px4_fmu-v6x_multicopter.px4`. Both are preserved unchanged; hashes and metadata are in `source-provenance.json`. The model differs from the earlier upload (including root-system layout/line XML and model version 7.7); its Stateflow files are byte-identical. The binary declares FMUv6X, PX4 v1.14.3, board ID 53. It is a packaged compiled image, not the generated C++/PX4 build project. Neither artifact establishes that the new receiver is integrated or target-built. MATLAB/Simulink or the authoritative generated project plus PX4 build toolchain is still required.
