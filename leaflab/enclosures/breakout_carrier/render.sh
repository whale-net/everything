#!/usr/bin/env bash
# Re-render the breakout-carrier previews beside this script.
#
#   OPENSCAD=/path/to/openscad ./render.sh
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

"$OPENSCAD" -o "$here/perfboard.png" --imgsize=1100,650 \
  --camera="0,0,0,45,0,25,130" "$here/perfboard.scad" >/dev/null
echo "wrote $here/perfboard.png"

"$OPENSCAD" -o "$here/breakout-carrier.png" --imgsize=1200,900 \
  --camera="0,4,12,42,0,26,290" -D show_lids=false \
  "$here/family.scad" >/dev/null
echo "wrote $here/breakout-carrier.png"

"$OPENSCAD" -o "$here/breakout-carrier-lids.png" --imgsize=1200,900 \
  --camera="0,6,14,36,0,22,340" "$here/family.scad" >/dev/null
echo "wrote $here/breakout-carrier-lids.png"

"$OPENSCAD" -o "$here/carrier-body.png" --imgsize=1000,800 \
  --camera="0,0,10,42,0,26,270" "$here/carrier_body.scad" >/dev/null
echo "wrote $here/carrier-body.png"
