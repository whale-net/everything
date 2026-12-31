#!/usr/bin/env bash
# Re-render the smart-pot previews beside this script.
#
#   OPENSCAD=/path/to/openscad ./render.sh
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

"$OPENSCAD" -o "$here/smart-pot.png" --imgsize=1100,900 \
  --camera="0,0,42,60,0,35,430" "$here/smart_pot.scad" >/dev/null
echo "wrote $here/smart-pot.png"

"$OPENSCAD" -o "$here/smart-pot-inside.png" --imgsize=1100,900 \
  --camera="0,0,10,20,0,20,380" "$here/smart_pot.scad" >/dev/null
echo "wrote $here/smart-pot-inside.png"

"$OPENSCAD" -o "$here/smart-pot-bottom.png" --imgsize=1100,900 \
  --camera="0,0,10,140,0,25,430" "$here/smart_pot.scad" >/dev/null
echo "wrote $here/smart-pot-bottom.png"
