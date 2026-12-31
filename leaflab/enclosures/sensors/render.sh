#!/usr/bin/env bash
# Renders the pinned and bare variants of each board model to PNG.
#
#   OPENSCAD=/path/to/openscad ./render.sh
#
# Writes <board>-pins.png and <board>-no-pins.png beside this script.
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# board:center_x,center_y,center_z:view_distance
specs=(
  "sht31d:5,6,0:46"
  "ccs811:10.5,7.5,0:72"
  "tca9548a:15.75,10.7,0:98"
  "soil_moisture:11.5,46,0:210"
  "bh1750:5.25,6.95,0:52"
)

for spec in "${specs[@]}"; do
  IFS=: read -r board centre dist <<<"$spec"
  cam="$centre,55,0,25,$dist"
  for variant in true false; do
    out="$here/$board-$([ "$variant" = true ] && echo pins || echo no-pins).png"
    "$OPENSCAD" -o "$out" --imgsize=900,650 --camera="$cam" \
      -D "pins=$variant" "$here/$board.scad" >/dev/null
    echo "wrote $out"
  done
done
