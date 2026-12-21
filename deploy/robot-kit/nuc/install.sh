#!/usr/bin/env bash
# Local installation only. Never downloads, flashes, enrolls or starts services.
set -euo pipefail
KIT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd -- "$KIT_DIR/../../.." && pwd)
MAP_DIR="$REPO_ROOT/edge/ros/orgcs_local_map"
NAV_DIR="$REPO_ROOT/edge/ros/orgcs_nav"
WITH_NAV=false
MODE=dry-run
EDGE_BINARY=''
EDGE_SHA256=''
EDGE_ENV=''
ROBOT_USER=${ROBOT_USER:-${SUDO_USER:-${USER:-}}}
ROS_DOMAIN_ID=''
usage() {
    cat <<'EOF'
Usage: install.sh [--dry-run | --apply] --edge-binary PATH
                  [--edge-sha256 FULL_SHA256] [--robot-user LOGIN]
                  --ros-domain-id NUMBER [--edge-env PATH]
                  [--with-nav]
Default: print all actions. --apply requires root and an independently trusted
full SHA-256. Existing edge.env and ros.env are preserved unless --edge-env is
explicitly supplied (edge.env only). No service is started or restarted.
An existing ros.env must contain the same ROS_DOMAIN_ID as the required flag.
--with-nav copies the offline navigation module and installs its dry-run unit.
The navigation unit is never enabled or started by this installer.
EOF
}
die() { printf 'install: %s\n' "$*" >&2; exit 1; }
while (( $# )); do
    case $1 in
        --dry-run) MODE=dry-run; shift ;;
        --apply) MODE=apply; shift ;;
        --with-nav) WITH_NAV=true; shift ;;
        --edge-binary|--edge-sha256|--robot-user|--ros-domain-id|--edge-env)
            (( $# >= 2 )) || die "missing value for $1"
            case $1 in
                --edge-binary) EDGE_BINARY=$2 ;;
                --edge-sha256) EDGE_SHA256=$2 ;;
                --robot-user) ROBOT_USER=$2 ;;
                --ros-domain-id) ROS_DOMAIN_ID=$2 ;;
                --edge-env) EDGE_ENV=$2 ;;
            esac
            shift 2 ;;
        -h|--help) usage; exit 0 ;;
        *) die "unknown argument: $1" ;;
    esac
done
[[ $MODE != apply || $EUID == 0 ]] || die '--apply requires root'
[[ -n $EDGE_BINARY && -f $EDGE_BINARY && -r $EDGE_BINARY ]] || die '--edge-binary must name a readable regular file'
[[ $ROBOT_USER =~ ^[a-z_][a-z0-9_-]*\$?$ ]] || die 'set --robot-user to an existing login'
[[ -n $ROS_DOMAIN_ID ]] || die '--ros-domain-id is required (unique per robot on shared Wi-Fi)'
[[ $ROS_DOMAIN_ID =~ ^[0-9]{1,3}$ ]] && (( 10#$ROS_DOMAIN_ID <= 232 )) || die 'ROS domain must be 0..232'
ROS_DOMAIN_ID=$((10#$ROS_DOMAIN_ID))
command -v python3 >/dev/null || die 'Python 3 is required'
command -v sha256sum >/dev/null || die 'sha256sum is required'
for source in "$MAP_DIR/orgcs_local_map.py" "$MAP_DIR/local_map_core.py" "$MAP_DIR/run_fastlio.sh" \
    "$KIT_DIR/slam/run.sh.template" "$KIT_DIR/slam/mid360_pc2.yaml"; do
    [[ -f $source && -r $source ]] || die "missing source: $source; install from the repository checkout"
done
if [[ $WITH_NAV == true ]]; then
    for source in "$NAV_DIR/node.py" "$NAV_DIR/sim.py" "$NAV_DIR/orgcs-nav.service" "$NAV_DIR/README.md" \
        "$NAV_DIR"/core/*.py; do
        [[ -f $source && -r $source ]] || die "missing source: $source; install from the repository checkout"
    done
fi
check_ros_domain() {
    python3 - "$1" "$ROS_DOMAIN_ID" <<'PY'
import pathlib, re, shlex, sys
try:
    values = []
    for line in pathlib.Path(sys.argv[1]).read_text().splitlines():
        match = re.match(r'^\s*ROS_DOMAIN_ID\s*=(.*)$', line)
        if match:
            values.append(shlex.split(match[1]))
    if values != [[sys.argv[2]]]:
        raise ValueError('expected exactly one matching ROS_DOMAIN_ID assignment')
except (OSError, ValueError) as error:
    sys.exit(f'install: {sys.argv[1]} must match --ros-domain-id {sys.argv[2]}; '
             f'edit it explicitly before installation ({error})')
PY
}
if [[ -e /etc/orgcs/ros.env || -L /etc/orgcs/ros.env ]]; then
    check_ros_domain /etc/orgcs/ros.env
fi
account=$(getent passwd "$ROBOT_USER") || die 'robot user does not exist'
IFS=: read -r _ _ _ _ _ ROBOT_HOME _ <<< "$account"
# Literal values are substituted into systemd units, so refuse specifiers and whitespace.
[[ $ROBOT_HOME =~ ^/[a-zA-Z0-9_./-]+$ && $ROBOT_HOME != / ]] || die 'unsupported service home path'
ROBOT_GROUP=$(id -gn "$ROBOT_USER")
[[ $MODE != apply || $ROBOT_USER != root ]] || die 'use an ordinary --robot-user, not root'
[[ -z $EDGE_ENV || ( -f $EDGE_ENV && -r $EDGE_ENV ) ]] || die '--edge-env must be readable'
ACTUAL_SHA256=$(sha256sum -- "$EDGE_BINARY")
ACTUAL_SHA256=${ACTUAL_SHA256%% *}
if [[ -n $EDGE_SHA256 ]]; then
    [[ $EDGE_SHA256 =~ ^[[:xdigit:]]{64}$ ]] || die '--edge-sha256 requires exactly 64 hex digits'
    [[ ${EDGE_SHA256,,} == "$ACTUAL_SHA256" ]] || die 'edge binary SHA-256 mismatch'
elif [[ $MODE == apply ]]; then
    die '--apply requires --edge-sha256 from the trusted build manifest'
fi
printf 'Mode: %s; edge SHA-256: %s\n' "$MODE" "$ACTUAL_SHA256"
if [[ -z $EDGE_SHA256 ]]; then printf 'Dry run only: checksum calculated, but no trusted digest supplied.\n'; fi
UNITS=(orgcs-edge orgcs-fastlio orgcs-local-map livox-driver orgcs-lidar-bridge)
if [[ $MODE == apply ]]; then
    [[ -f /etc/os-release && -f /opt/ros/humble/setup.bash ]] || die 'Ubuntu 22.04 and ROS Humble must already be installed'
    # shellcheck disable=SC1091
    source /etc/os-release
    [[ ${ID:-} == ubuntu && ${VERSION_ID:-} == 22.04 ]] || die 'only Ubuntu 22.04 is supported'
    for unit in "${UNITS[@]}"; do
        if systemctl is-active --quiet "$unit"; then
            die "$unit is active; disarm and stop this stack separately before installation"
        fi
    done
    if [[ $WITH_NAV == true ]] && systemctl is-active --quiet orgcs-nav; then
        die 'orgcs-nav is active; stop it separately before installation'
    fi
fi
STAMP=$(date -u +%Y%m%dT%H%M%S%N)
run() {
    printf '+ '; printf '%q ' "$@"; printf '\n'
    if [[ $MODE == apply ]]; then "$@"; fi
}
render() {
    python3 - "$1" "$ROBOT_USER" "$ROBOT_HOME" "$ROS_DOMAIN_ID" <<'PY'
import pathlib, sys
text = pathlib.Path(sys.argv[1]).read_text()
for token, value in zip(('ROBOT_USER', 'ROBOT_HOME', 'ROS_DOMAIN_ID'), sys.argv[2:]):
    text = text.replace('@' + token + '@', value)
sys.stdout.write(text)
PY
}
STAGED=''
trap 'if [[ -n $STAGED ]]; then rm -f -- "$STAGED"; fi' EXIT
put() {
    local source=$1 destination=$2 mode=$3 group=$4 rendered=${5:-false} owner=${6:-root}
    if [[ $MODE == dry-run ]]; then
        printf '+ %s %s -> %s (%s:%s %s; unchanged files skipped; replacements backed up as .bak-%s)\n' \
            "$([[ $rendered == true ]] && echo render || echo copy)" "$source" "$destination" "$owner" "$group" "$mode" "$STAMP"
        if [[ $rendered == true ]]; then render "$source" >/dev/null; fi
        return
    fi
    # Stage beside the destination for atomic rename, including a running binary.
    STAGED=$(mktemp "${destination}.new-XXXXXX")
    if [[ $rendered == true ]]; then render "$source" >"$STAGED"; else cat -- "$source" >"$STAGED"; fi
    if [[ $destination == /usr/local/bin/orgcs-edge ]]; then
        local staged_sha
        staged_sha=$(sha256sum -- "$STAGED")
        [[ ${staged_sha%% *} == "$ACTUAL_SHA256" ]] || die 'edge binary changed during installation'
    fi
    if [[ -f $destination && ! -L $destination ]] && cmp -s -- "$STAGED" "$destination"; then
        rm -f -- "$STAGED"
        STAGED=''
        chmod "$mode" "$destination"
        chown "$owner:$group" "$destination"
        printf 'Unchanged: %s\n' "$destination"
        return
    fi
    if [[ -e $destination || -L $destination ]]; then
        [[ ! -d $destination ]] || die "destination is a directory: $destination"
        cp -a -- "$destination" "${destination}.bak-${STAMP}"
        printf 'Backup: %s.bak-%s\n' "$destination" "$STAMP"
    fi
    chmod "$mode" "$STAGED"
    chown "$owner:$group" "$STAGED"
    mv -fT -- "$STAGED" "$destination"
    STAGED=''
    printf 'Installed: %s\n' "$destination"
}
run install -d -m 0755 /usr/local/bin /opt/orgcs /opt/orgcs/local_map
run install -d -m 0755 /etc/systemd/system /etc/systemd/system/orgcs-edge.service.d
run install -d -m 0750 -o root -g "$ROBOT_GROUP" /etc/orgcs
run install -d -m 0755 -o "$ROBOT_USER" -g "$ROBOT_GROUP" "$ROBOT_HOME/slam_ws" "$ROBOT_HOME/slam_ws/orgcs"
run usermod -aG dialout "$ROBOT_USER"
put "$EDGE_BINARY" /usr/local/bin/orgcs-edge 0755 root
if [[ -n $EDGE_ENV ]]; then
    put "$EDGE_ENV" /etc/orgcs/edge.env 0640 "$ROBOT_GROUP"
elif [[ -e /etc/orgcs/edge.env || -L /etc/orgcs/edge.env ]]; then
    printf 'Preserve existing /etc/orgcs/edge.env\n'
else
    put "$KIT_DIR/edge.env.template" /etc/orgcs/edge.env 0640 "$ROBOT_GROUP"
fi
if [[ -e /etc/orgcs/ros.env || -L /etc/orgcs/ros.env ]]; then
    printf 'Preserve existing /etc/orgcs/ros.env (verified ROS_DOMAIN_ID=%s)\n' "$ROS_DOMAIN_ID"
else
    put "$KIT_DIR/ros.env.template" /etc/orgcs/ros.env 0640 "$ROBOT_GROUP" true
fi
for unit in "${UNITS[@]}"; do
    put "$KIT_DIR/systemd/$unit.service" "/etc/systemd/system/$unit.service" 0644 root true
done
put "$KIT_DIR/systemd/state.conf" /etc/systemd/system/orgcs-edge.service.d/state.conf 0644 root
for node in orgcs_local_map.py local_map_core.py; do
    put "$MAP_DIR/$node" "/opt/orgcs/local_map/$node" 0644 root
done
if [[ $WITH_NAV == true ]]; then
    run install -d -m 0755 /opt/orgcs/nav /opt/orgcs/nav/core
    for source in "$NAV_DIR/node.py" "$NAV_DIR/sim.py" "$NAV_DIR/README.md"; do
        put "$source" "/opt/orgcs/nav/${source##*/}" 0644 root
    done
    for source in "$NAV_DIR"/core/*.py; do
        put "$source" "/opt/orgcs/nav/core/${source##*/}" 0644 root
    done
    put "$NAV_DIR/orgcs-nav.service" /etc/systemd/system/orgcs-nav.service 0644 root true
    printf 'Navigation installed in dry-run mode; orgcs-nav remains disabled. Mapper nav_udp_port is opt-in.\n'
fi
put "$MAP_DIR/run_fastlio.sh" "$ROBOT_HOME/slam_ws/orgcs/run_fastlio.sh" 0755 "$ROBOT_GROUP" false "$ROBOT_USER"
put "$KIT_DIR/slam/run.sh.template" "$ROBOT_HOME/slam_ws/orgcs/run.sh" 0755 "$ROBOT_GROUP" true "$ROBOT_USER"
put "$KIT_DIR/slam/mid360_pc2.yaml" "$ROBOT_HOME/slam_ws/orgcs/mid360_pc2.yaml" 0644 "$ROBOT_GROUP" false "$ROBOT_USER"
put "$KIT_DIR/orgcs-lidar-bridge.py" /opt/orgcs/orgcs-lidar-bridge.py 0644 root
for script in run_local_map.sh run_livox.sh run_lidar_bridge.sh; do
    put "$KIT_DIR/$script" "/opt/orgcs/$script" 0755 root
done
printf '\nManual workspace preparation (not executed):\n'
cat "$KIT_DIR/slam/BUILD-STEPS.txt"
for prerequisite in "$ROBOT_HOME/ws_livox/install/setup.bash" "$ROBOT_HOME/slam_ws/install/setup.bash"; do
    if [[ -f $prerequisite ]]; then printf 'Found: %s\n' "$prerequisite"; else printf 'REQUIRED before start: %s\n' "$prerequisite"; fi
done
run systemctl daemon-reload
run systemctl enable "${UNITS[@]}"
printf '\nEnabled only. Finish workspace builds, ros.env, MID360 JSON, edge.env, enrollment and key permissions before starting or rebooting.\n'
printf 'CA stack must also use ROS_DOMAIN_ID=%s; configuration is a separate owner-managed step.\n' "$ROS_DOMAIN_ID"
