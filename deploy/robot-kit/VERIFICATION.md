# Local verification

Verified on 2026-12-04. All commands ran locally. No robot was contacted.
No installer apply, service start, flash, deployment or git commit was run.
No dependencies were added.

| Check | Result |
|---|---|
| `python3 deploy/robot-kit/px4/make_common.py --self-test` | Passed. Numeric equivalence, type differences, missing names, exclusions and malformed inputs are covered. |
| Regenerate from both reference dumps | Passed. 878 names in each input. 403 common parameters, 71 differences and 15 matched exclusion groups. |
| Independent common/difference check | Exact eligible intersection. No differing or policy-excluded name in common.params. |
| Policy count | 474 excluded names. 70 also differ. HEADING_D is the remaining omitted difference. Counts overlap. |
| Regeneration stability | Both output files match the generator byte for byte. |
| `bash -n` on every NUC shell script | Passed. |
| `python3 deploy/robot-kit/nuc/test_install.py` | Ten tests passed. Required domain, domain mismatch refusal, rendered service paths/domains, canonical sources, live launch/command parity, exact temporary file copies with ownership requests recorded, and argument/checksum/apply guards. Dry-run mutating commands are guarded. |
| Explicit dry run with a dummy binary in a temporary directory | Passed. Every planned file action, daemon-reload and enable was printed. No start/restart. |
| Local map core tests | Ten tests passed against `edge/ros/orgcs_local_map/`, the canonical source used by the installer. |
| LiDAR bridge `--self-test` | Passed. |
| Python syntax, Markdown links and whitespace | Syntax, links and non-YAML whitespace passed. Captured YAML retains its original trailing whitespace, including the verbatim active config. |
| Host-data scan outside reference/ | Only intentional numeric IPv4 loopback defaults; host-specific values and credentials remain placeholders. |
| Live launch parity | Both captured run.sh files match the template byte for byte after domain substitution. Active YAML and canonical watchdog match their captures byte for byte. Watchdog MD5: `c37dcdc9d28c9ab8749ffa67c625fbf1`. |
| Script review | All NUC scripts compared against live nuc-config.txt commands where present; details in [nuc/SOURCES.md](nuc/SOURCES.md). |
| `.gitignore` | Reference snapshots are ignored by Git. |
| ShellCheck | Unavailable in this environment. No dependency was installed to run it. |

Repeat the portable checks from the repo root:

```bash
python3 deploy/robot-kit/px4/make_common.py --self-test
python3 deploy/robot-kit/px4/make_common.py \
  deploy/robot-kit/reference/ugv-201/px4-parameters.params \
  deploy/robot-kit/reference/ugv-202/px4-parameters.params \
  --label-a ugv-201 --label-b ugv-202
python3 deploy/robot-kit/nuc/test_install.py
for script in deploy/robot-kit/nuc/*.sh deploy/robot-kit/nuc/slam/run.sh.template \
  edge/ros/orgcs_local_map/run_fastlio.sh; do bash -n "$script" || exit 1; done
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover \
  -s edge/ros/orgcs_local_map -p test_local_map_core.py
PYTHONDONTWRITEBYTECODE=1 python3 deploy/robot-kit/nuc/orgcs-lidar-bridge.py --self-test
if command -v shellcheck >/dev/null; then shellcheck deploy/robot-kit/nuc/*.sh; fi
```

The explicit dry run used a temporary dummy Edge binary, its calculated full
SHA-256, the local login and `--ros-domain-id 43`. It printed the canonical
mapper sources and all three robot-owned `slam_ws/orgcs/` destinations, followed
by daemon-reload and enable. No system files or services were changed. Temporary
file-install tests exercised copy/render, backups and atomic replacement with
`chown` recorded rather than executed; they do not prove privileged ownership.

New or adapted behavior still untested on hardware:

| Item | Remaining verification |
|---|---|
| `install.sh` and required domain preflight | Root apply, actual owners/groups, permissions, systemd reload/enable and rollback on a target NUC. Existing ros.env is preserved only when its domain matches the flag. |
| ROS command wrappers | Local map uses the captured command; Livox uses the captured wait loops and launch arguments with variables. The captured `/bin/bash -lc` invocation is retained for ROS launches. Wrapper packaging, `/etc/orgcs/ros.env`, configurable JSON path and the explicit 135 s start timeout need target-system validation. |
| LiDAR bridge integration | Repo Python source and offline self-test are reused unchanged. No bridge unit appears in either live nuc-config.txt. Its kit path, Livox dependency and shared domain need ROS/web data verification on hardware. |
| Canonical watchdog under another login | The exact live/repository file retains `/home/ansl/slam_ws/*` in its forced-kill executable match. Launching uses `$HOME`, but forced cleanup of a stuck process under a different home is unverified and may miss it. Preserved verbatim as requested; validate restart/stop behavior before accepting another login. |
| Shared domain across the whole robot | Confirm Livox, FAST-LIO, mapper, bridge and owner-managed CA all use the selected domain, with a unique domain on each robot sharing Wi-Fi. CA configuration is outside this installer. |
| Edge/template integration | StateDirectory, current Edge env defaults, manual-v2 serial access, map reset and NAV_AUTO need verification on the target robot. Outdoor NAV_AUTO remains unverified in the supplied evidence. |

The snapshots now include the active FAST-LIO launch script/config. Missing
handoffs remain the full trusted firmware digest, flash tool, workspace source
revisions, patches and reproducible build evidence. Firmware CRC/version, ROS
sensor data, powered behavior and an end-to-end hardware install have not been
verified here. No robot was contacted.
