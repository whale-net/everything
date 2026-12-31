#!/usr/bin/env bash
# Renders the bare, top-pinned and bottom-pinned variants of each board to PNG.
#
#   OPENSCAD=/path/to/openscad ./render.sh
#
# Writes <board>-no-pins.png, <board>-pins-top.png and <board>-pins-bottom.png
# beside this script.
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# board:center_x,center_y,center_z:view_distance
specs=(
  "sht31d:6,5,0:48"
  "ccs811:10.5,7.5,0:72"
  "tca9548a:15.75,10.7,0:98"
  "soil_moisture:11.5,46,0:210"
  "bh1750:6.95,5.25,0:52"
)

for spec in "${specs[@]}"; do
  IFS=: read -r board centre dist <<<"$spec"
  cam="$centre,55,0,25,$dist"

  "$OPENSCAD" -o "$here/$board-no-pins.png" --imgsize=900,650 \
    --camera="$cam" -D "pins=false" "$here/$board.scad" >/dev/null
  echo "wrote $here/$board-no-pins.png"

  for side in top bottom; do
    "$OPENSCAD" -o "$here/$board-pins-$side.png" --imgsize=900,650 \
      --camera="$cam" -D "pins=true" -D "pins_side=\"$side\"" \
      "$here/$board.scad" >/dev/null
    echo "wrote $here/$board-pins-$side.png"
  done
done
