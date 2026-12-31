#!/usr/bin/env bash
# Re-render the smart-pot previews beside this script.
#
#   OPENSCAD=/path/to/openscad ./render.sh
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

"$OPENSCAD" -o "$here/smart-pot.png" --imgsize=1100,900 \
  --camera="0,0,45,60,0,35,440" "$here/smart_pot.scad" >/dev/null
echo "wrote $here/smart-pot.png"

"$OPENSCAD" -o "$here/smart-pot-inside.png" --imgsize=1100,900 \
  --camera="0,0,10,20,0,20,380" "$here/smart_pot.scad" >/dev/null
echo "wrote $here/smart-pot-inside.png"

"$OPENSCAD" -o "$here/smart-pot-bottom.png" --imgsize=1100,900 \
  --camera="0,0,10,140,0,25,430" "$here/smart_pot.scad" >/dev/null
echo "wrote $here/smart-pot-bottom.png"

"$OPENSCAD" -o "$here/sensor-clip.png" --imgsize=1000,800 \
  --camera="70,0,93,65,0,40,180" "$here/sensor_clip.scad" >/dev/null
echo "wrote $here/sensor-clip.png"

"$OPENSCAD" -o "$here/smart-pot-clip.png" --imgsize=1100,900 \
  --camera="0,0,48,60,0,20,470" "$here/preview.scad" >/dev/null
echo "wrote $here/smart-pot-clip.png"
