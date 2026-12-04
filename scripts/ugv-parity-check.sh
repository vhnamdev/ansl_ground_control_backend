#!/usr/bin/env bash
# Read-only UGV comparison. Usage: scripts/ugv-parity-check.sh <hostA> <hostB> [outdir]
# Example: scripts/ugv-parity-check.sh ansl@100.123.80.81 ansl@100.123.80.82 ./parity
# Requires Bash and SSH locally; missing remote tools/data are reported in the output.
set -euo pipefail

if (( $# < 2 || $# > 3 )); then
    printf 'Usage: %s <hostA> <hostB> [outdir]\n' "$0" >&2
    exit 2
fi
hosts=("$1" "$2")
labels=("${1##*@}" "${2##*@}")
for label in "${labels[@]}"; do
    if [[ ! $label =~ ^[[:alnum:]][[:alnum:].:_-]*$ ]]; then
        printf 'Invalid host label: %s\n' "$label" >&2
        exit 2
    fi
done
if [[ ${labels[0]} == "${labels[1]}" ]]; then
    printf 'Hosts must have distinct host parts for separate output directories.\n' >&2
    exit 2
fi
outdir=${3:-"ugv-parity-$(date +%Y%m%d-%H%M%S)"}
sections=(systemd ros-workspaces edge-env edge-env-expected devices-and-scripts wifi)
umask 077
mkdir -p -- "$outdir"

for i in 0 1; do
    dest=$outdir/${labels[i]}
    mkdir -p -- "$dest"
    for section in "${sections[@]}"; do
        : > "$dest/$section.txt"
    done
    # bash -s receives only this literal script; host strings never enter shell code.
    if ssh -o BatchMode=yes -o ConnectTimeout=8 -- "${hosts[i]}" 'bash -s' > "$dest/collection.txt" <<'REMOTE'
set -uo pipefail
export LC_ALL=C
shopt -s nullglob
section() { printf '\n@@UGV_PARITY:%s@@\n' "$1"; }

section systemd
units=()
if [[ -d /etc/systemd/system ]]; then
    while IFS= read -r entry; do
        name=${entry##*/}
        name=${name%.d}
        if [[ $name =~ nuc|ca-|livox|dock|foxglove|xrce|ugv|orgcs|lidar|camera ]]; then
            units+=("$name")
        fi
    done < <(find /etc/systemd/system -mindepth 1 -maxdepth 1 \
        \( -type f -o -type l -o -name '*.d' \) -print 2>/dev/null | sort)
fi
if (( ${#units[@]} )); then
    while IFS= read -r unit; do
        printf '\nUNIT %s\n' "$unit"
        enabled=$(systemctl is-enabled -- "$unit" 2>/dev/null) || :
        active=$(systemctl is-active -- "$unit" 2>/dev/null) || :
        printf 'enabled: %s\nactive: %s\n' "${enabled:-unavailable}" "${active:-unavailable}"
        systemctl cat -- "$unit" 2>/dev/null |
            awk 'toupper($0) ~ /KEY|SECRET|PASS|TOKEN/ {print "<redacted>"; next} {print}' || :
    done < <(printf '%s\n' "${units[@]}" | sort -u)
else
    printf '(no matching units)\n'
fi

section ros-workspaces
workspaces=("$HOME"/*_ws "$HOME"/ws_*)
for ws in "${workspaces[@]}"; do
    [[ -d $ws ]] || continue
    printf '\nWORKSPACE %s\n' "${ws##*/}"
    if [[ ! -d $ws/src ]]; then
        printf '(no src directory)\n'
        continue
    fi
    (
        cd -- "$ws" || exit 0
        printf 'TOP-LEVEL src entries\n'
        find src -mindepth 1 -maxdepth 1 -printf '%P\n' 2>/dev/null | sort
        printf 'PACKAGES (manifest name, path, git HEAD)\n'
        while IFS= read -r -d '' manifest; do
            pkg=${manifest%/package.xml}
            # XML name text may span lines. No XML parser is required on the NUC.
            name=$(awk 'BEGIN {RS="</name>"} /<name[[:space:]]*>/ {
                sub(/^.*<name[[:space:]]*>/, ""); gsub(/[[:space:]]+/, " ");
                sub(/^ /, ""); sub(/ $/, ""); print; exit
            }' "$manifest" 2>/dev/null) || :
            head=$(git -C "$pkg" rev-parse HEAD 2>/dev/null) || head='(not a git repository)'
            printf '%s\t%s\t%s\n' "${name:-unknown}" "$pkg" "$head"
        done < <(find src -type f -name package.xml -print0 2>/dev/null | sort -z)
        printf 'TOP-LEVEL git HEADs\n'
        for pkg in src/*; do
            [[ -d $pkg ]] || continue
            if head=$(git -C "$pkg" rev-parse HEAD 2>/dev/null); then
                printf '%s\t%s\n' "$pkg" "$head"
            fi
        done
        printf 'SOURCE SHA256 (paths relative to workspace)\n'
        while IFS= read -r -d '' file; do
            sha256sum -- "$file" 2>/dev/null || :
        done < <(find src -type f \( -name '*.yaml' -o -name '*.py' -o -name '*.launch.py' \) \
            -print0 2>/dev/null | sort -z)
    )
done

section edge-env
if [[ -r /etc/orgcs/edge.env ]]; then
    awk '
        /^[[:space:]]*(export[[:space:]]+)?ORGCS_EDGE_(ROBOT_ID|DISPLAY_NAME)[[:space:]]*=/ {next}
        toupper($0) ~ /KEY|SECRET|PASS|TOKEN|NATS_URL/ {
            if (index($0, "=")) {sub(/=.*/, "=<redacted>"); print}
            else {print "<redacted>"}
            next
        }
        {print}
    ' /etc/orgcs/edge.env
else
    printf '(edge.env missing or unreadable)\n'
fi
section edge-env-expected
if [[ -r /etc/orgcs/edge.env ]]; then
    awk '/^[[:space:]]*(export[[:space:]]+)?ORGCS_EDGE_(ROBOT_ID|DISPLAY_NAME)[[:space:]]*=/ {
        if (toupper($0) ~ /KEY|SECRET|PASS|TOKEN|NATS_URL/) sub(/=.*/, "=<redacted>")
        print
    }' /etc/orgcs/edge.env
fi

section devices-and-scripts
printf 'ORGCS SCRIPT SHA256\n'
for file in /usr/local/bin/orgcs-*; do
    [[ -f $file ]] || continue
    sha256sum -- "$file" 2>/dev/null || :
done
printf 'SERIAL BY-ID\n'
for file in /dev/serial/by-id/*; do
    printf '%s -> %s\n' "${file##*/}" "$(readlink -- "$file" 2>/dev/null || :)"
done
printf 'SERIAL HOLDERS (visible to current user; inaccessible processes omitted)\n'
for device in /dev/ttyUSB* /dev/ttyACM*; do
    printf 'DEVICE %s\n' "$device"
    held=false
    for proc in /proc/[0-9]*; do
        for fd in "$proc"/fd/*; do
            target=$(readlink -- "$fd" 2>/dev/null) || continue
            [[ $target == "$device" ]] || continue
            comm=$(cat "$proc/comm" 2>/dev/null) || comm=unknown
            printf 'pid=%s process=%s\n' "${proc##*/}" "$comm"
            held=true
            break
        done
    done
    "$held" || printf '(no visible holder)\n'
done

section wifi
printf 'NAME\tAUTOCONNECT\tAUTOCONNECT-PRIORITY\n'
if command -v nmcli >/dev/null 2>&1; then
    while IFS= read -r uuid; do
        [[ -n $uuid ]] || continue
        type=$(nmcli -g connection.type connection show uuid "$uuid" 2>/dev/null) || continue
        [[ $type == 802-11-wireless || $type == wifi ]] || continue
        name=$(nmcli -g connection.id connection show uuid "$uuid" 2>/dev/null) || name=unavailable
        auto=$(nmcli -g connection.autoconnect connection show uuid "$uuid" 2>/dev/null) || auto=unavailable
        priority=$(nmcli -g connection.autoconnect-priority connection show uuid "$uuid" 2>/dev/null) || priority=unavailable
        printf '%s\t%s\t%s\n' "$name" "$auto" "$priority"
    done < <(nmcli -g UUID connection show 2>/dev/null | sort) | sort
else
    printf '(nmcli unavailable)\n'
fi
exit 0
REMOTE
    then
        # Split locally; the collected stream already contains redacted values only.
        for section in "${sections[@]}"; do
            awk -v marker="@@UGV_PARITY:$section@@" '
                /^@@UGV_PARITY:.*@@$/ {inside=($0 == marker); next}
                inside {print}
            ' "$dest/collection.txt" > "$dest/$section.txt"
        done
    else
        status=$?
        printf 'SSH collection failed for %s (exit %s).\n' "${hosts[i]}" "$status" >&2
        exit "$status"
    fi
done

printf 'Collected: %s\n' "$outdir"
for section in "${sections[@]}"; do
    printf '\n%s' "$section"
    [[ $section != edge-env-expected ]] || printf ' (expected robot identity differences)'
    printf '\n'
    if cmp -s -- "$outdir/${labels[0]}/$section.txt" "$outdir/${labels[1]}/$section.txt"; then
        printf 'SAME\n'
    else
        diff -u -- "$outdir/${labels[0]}/$section.txt" "$outdir/${labels[1]}/$section.txt" || :
    fi
done
exit 0
