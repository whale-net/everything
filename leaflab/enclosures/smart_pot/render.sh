#!/usr/bin/env bash
# Re-render the smart-pot previews beside this script.
#
#   OPENSCAD=/path/to/openscad ./render.sh
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

"$OPENSCAD" -D 'preview_part="pot"' -o "$here/smart-pot.png" --imgsize=1100,900 \
  --camera="0,0,45,60,0,35,440" "$here/preview.scad" >/dev/null
echo "wrote $here/smart-pot.png"

"$OPENSCAD" -D 'preview_part="pot"' -o "$here/smart-pot-inside.png" --imgsize=1100,900 \
  --camera="0,0,10,20,0,20,380" "$here/preview.scad" >/dev/null
echo "wrote $here/smart-pot-inside.png"

"$OPENSCAD" -D 'preview_part="pot"' -o "$here/smart-pot-bottom.png" --imgsize=1100,900 \
  --camera="0,0,10,140,0,25,430" "$here/preview.scad" >/dev/null
echo "wrote $here/smart-pot-bottom.png"

"$OPENSCAD" -o "$here/smart-pot-preview.png" --imgsize=1100,900 \
  --camera="0,0,40,60,0,20,600" "$here/preview.scad" >/dev/null
echo "wrote $here/smart-pot-preview.png"
