#!/usr/bin/env bash
# Re-render the breakout-box previews beside this script.
#
#   OPENSCAD=/path/to/openscad ./render.sh
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

"$OPENSCAD" -o "$here/breakout-family.png" --imgsize=1200,850 \
  --camera="5,0,18,60,0,35,280" "$here/family.scad" >/dev/null
echo "wrote $here/breakout-family.png"

"$OPENSCAD" -o "$here/mux-box.png" --imgsize=1000,800 \
  --camera="0,0,10,60,0,40,230" "$here/mux_box.scad" >/dev/null
echo "wrote $here/mux-box.png"

"$OPENSCAD" -o "$here/sensor-box.png" --imgsize=1000,800 \
  --camera="0,0,8,60,0,40,165" "$here/sensor_box.scad" >/dev/null
echo "wrote $here/sensor-box.png"
