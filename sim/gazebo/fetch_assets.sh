#!/usr/bin/env bash
# Download the visual assets for the Gazebo world into sim/gazebo/models (git-ignored, ~60 MB).
# Fuel models come from fuel.gazebosim.org, PBR textures from ambientCG (CC0). Licenses: models/LICENSES.md.
# Idempotent: skips when models/.fetched exists. Needs curl + unzip + internet the first time only.
set -euo pipefail
M=$(cd "$(dirname "$0")" && pwd)/models
[[ -f $M/.fetched ]] && exit 0
mkdir -p "$M"; tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

fuel() { # fuel "<Fuel model name>" <local dir>
  curl -sfL -o "$tmp/m.zip" "https://fuel.gazebosim.org/1.0/OpenRobotics/models/${1// /%20}.zip"
  rm -rf "${M:?}/$2"; mkdir -p "$M/$2"; unzip -qo "$tmp/m.zip" -d "$M/$2"; rm -rf "$M/$2/thumbnails"
  # OBJ/MTL and some DAE files name their textures without a path: symlink them next to the meshes
  if [[ -d $M/$2/materials/textures && -d $M/$2/meshes ]]; then (cd "$M/$2/meshes" && for f in ../materials/textures/*; do ln -sfn "$f" .; done); fi
}
tex() { # tex <ambientCG id> <local dir>  (keeps colour, GL normal and roughness maps)
  curl -sfL -o "$tmp/t.zip" "https://ambientcg.com/get?file=$1_1K-JPG.zip"
  rm -rf "${M:?}/$2"; mkdir -p "$M/$2"
  unzip -qo -j "$tmp/t.zip" "$1_1K-JPG_Color.jpg" "$1_1K-JPG_NormalGL.jpg" "$1_1K-JPG_Roughness.jpg" -d "$M/$2"
}

echo "fetching Fuel models into $M"
fuel "X3 UAV" x3_uav
# the X3 package ships ~15 other airframes (90 MB); keep what we use
find "$M/x3_uav/meshes" -type f ! -name 'x3.*' ! -name 'propeller_c*w.dae' -delete
fuel "Clearpath Robotics Husky A200" husky
fuel "CERBERUS_ANYMAL_B_VISUALS_ONLY" anymal_b
fuel "Rescue Randy" rescue_randy
rm -f "$M"/rescue_randy/materials/textures/*Thermal* "$M"/rescue_randy/materials/textures/*normal*
fuel "Rescue Randy Sitting" rescue_randy_sitting
rm -f "$M"/rescue_randy_sitting/materials/textures/*Thermal*
for p in "Oak tree:oak_tree" "Pine Tree:pine_tree" "Jersey Barrier:jersey_barrier" "Construction Barrel:construction_barrel" \
         "Hatchback red:hatchback_red" "Pickup:pickup" "SUV:suv" "Dumpster:dumpster" "Collapsed House:collapsed_house" \
         "Lamp Post:lamp_post" "Fire hydrant:fire_hydrant"; do
  fuel "${p%%:*}" "${p##*:}"
done
echo "fetching ambientCG textures"
tex Facade006 tex_facade_glass
tex Facade018A tex_facade_brick
tex Concrete034 tex_concrete
tex Asphalt026C tex_asphalt
tex Grass004 tex_grass
touch "$M/.fetched"; du -sh "$M"
