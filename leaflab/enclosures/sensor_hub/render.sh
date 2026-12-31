#!/usr/bin/env bash
# Re-render the sensor-hub previews beside this script.
#
#   OPENSCAD=/path/to/openscad ./render.sh
set -euo pipefail

OPENSCAD="${OPENSCAD:-openscad}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

"$OPENSCAD" -o "$here/sensor-hub.png" --imgsize=1100,850 \
  --camera="12,0,8,34,0,22,205" -D show_lids=false \
  "$here/family.scad" >/dev/null
echo "wrote $here/sensor-hub.png"

"$OPENSCAD" -o "$here/sensor-hub-lids.png" --imgsize=1100,850 \
  --camera="12,0,16,30,0,18,300" -D show_wires=false \
  "$here/family.scad" >/dev/null
echo "wrote $here/sensor-hub-lids.png"

"$OPENSCAD" -o "$here/sensor-hub-body.png" --imgsize=1000,800 \
  --camera="12,0,8,34,0,22,190" "$here/hub_body.scad" >/dev/null
echo "wrote $here/sensor-hub-body.png"
