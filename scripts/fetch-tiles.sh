#!/usr/bin/env bash
# Builds the self-hosted basemap bundle (ADR-010) into deploy/tiles/data:
#   orgcs.pmtiles          vector tiles for the lab area (Protomaps / OSM, ODbL)
#   style/{light,dark}.json MapLibre styles (templated by the gateway)
#   fonts/, sprites/        glyphs and sprites used by the styles
#
# Only the bounding box is downloaded (HTTP range requests on the daily
# Protomaps planet build), never the whole planet. Run once per site, then the
# map works fully offline / LAN-only.
#
# Env overrides:
#   ORGCS_TILES_BBOX     minLon,minLat,maxLon,maxLat  (default: central Hanoi)
#   ORGCS_TILES_MAXZOOM  default 15 (z16+ is overzoomed client-side)
#   ORGCS_TILES_BUILD    Protomaps build key, e.g. 20261111 (default: newest)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/deploy/tiles/data"
CACHE="${XDG_CACHE_HOME:-$HOME/.cache}/orgcs"
BBOX="${ORGCS_TILES_BBOX:-105.75,20.97,105.92,21.09}"
MAXZOOM="${ORGCS_TILES_MAXZOOM:-15}"
SOURCE_NAME="orgcs"

PMTILES_VERSION="1.31.2"
BASEMAPS_VERSION="5.7.2"
ASSETS_COMMIT="028c18f713baecad011301ff7a69acc39bcc2ae7"
FONTS=("Noto Sans Regular" "Noto Sans Medium" "Noto Sans Italic")

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
need() { command -v "$1" >/dev/null || { echo "missing required tool: $1" >&2; exit 1; }; }
need curl; need tar; need node; need npm; need python3

mkdir -p "$CACHE" "$OUT"

# --- pmtiles CLI ------------------------------------------------------------
PMTILES="$CACHE/pmtiles-$PMTILES_VERSION"
if [[ ! -x "$PMTILES" ]]; then
  case "$(uname -s)-$(uname -m)" in
    Linux-x86_64) asset="go-pmtiles_${PMTILES_VERSION}_Linux_x86_64.tar.gz" ;;
    Linux-aarch64 | Linux-arm64) asset="go-pmtiles_${PMTILES_VERSION}_Linux_arm64.tar.gz" ;;
    *) echo "unsupported platform $(uname -s)-$(uname -m); install pmtiles manually" >&2; exit 1 ;;
  esac
  log "downloading pmtiles $PMTILES_VERSION"
  tmp="$(mktemp -d)"
  curl -fsSL "https://github.com/protomaps/go-pmtiles/releases/download/v${PMTILES_VERSION}/${asset}" | tar -xz -C "$tmp" pmtiles
  install -m 0755 "$tmp/pmtiles" "$PMTILES"
  rm -rf "$tmp"
fi

# --- vector tiles -------------------------------------------------------------
BUILD="${ORGCS_TILES_BUILD:-}"
if [[ -z "$BUILD" ]]; then
  BUILD="$(curl -fsSL https://build-metadata.protomaps.dev/builds.json |
    python3 -c 'import sys,json; print(json.load(sys.stdin)[-1]["key"].removesuffix(".pmtiles"))')"
fi
log "extracting bbox $BBOX (z0-$MAXZOOM) from Protomaps build $BUILD"
"$PMTILES" extract "https://build.protomaps.com/${BUILD}.pmtiles" "$OUT/$SOURCE_NAME.pmtiles.tmp" \
  --bbox="$BBOX" --maxzoom="$MAXZOOM" --download-threads=4
mv "$OUT/$SOURCE_NAME.pmtiles.tmp" "$OUT/$SOURCE_NAME.pmtiles"

# --- fonts and sprites --------------------------------------------------------
log "fetching basemaps-assets @ ${ASSETS_COMMIT:0:7}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
curl -fsSL "https://codeload.github.com/protomaps/basemaps-assets/tar.gz/$ASSETS_COMMIT" | tar -xz -C "$tmp"
src="$tmp/basemaps-assets-$ASSETS_COMMIT"
rm -rf "$OUT/fonts" "$OUT/sprites"
mkdir -p "$OUT/fonts" "$OUT/sprites/v4"
for f in "${FONTS[@]}"; do cp -r "$src/fonts/$f" "$OUT/fonts/"; done
cp "$src"/sprites/v4/{light,dark}{,@2x}.{json,png} "$OUT/sprites/v4/"

# --- styles -------------------------------------------------------------------
MOD="$CACHE/basemaps-$BASEMAPS_VERSION"
if [[ ! -f "$MOD/node_modules/@protomaps/basemaps/package.json" ]]; then
  log "installing @protomaps/basemaps $BASEMAPS_VERSION (cache)"
  mkdir -p "$MOD"
  npm install --silent --no-audit --no-fund --prefix "$MOD" "@protomaps/basemaps@$BASEMAPS_VERSION"
fi
node "$ROOT/scripts/tiles/gen-style.mjs" "$MOD" "$OUT/style" "$SOURCE_NAME"

cat >"$OUT/BUILD.txt" <<EOF
protomaps_build=$BUILD
bbox=$BBOX
maxzoom=$MAXZOOM
basemaps=$BASEMAPS_VERSION
assets=$ASSETS_COMMIT
generated=$(date -u +%Y-%m-%dT%H:%M:%SZ)
EOF

log "done: $(du -sh "$OUT" | cut -f1) in deploy/tiles/data"
"$PMTILES" show "$OUT/$SOURCE_NAME.pmtiles" | grep -E 'bounds|zoom|tile type' || true
