#!/bin/bash
# Runs model_viewer_test.mjs with the pinned node binary against a flat copy
# of model_viewer.js and model_scene.js.
set -euo pipefail

root="$TEST_SRCDIR/$TEST_WORKSPACE"
pkg="$root/leaflab/ui/modelassets"

node="$(find -L "$TEST_SRCDIR" -type f -name node -perm -u+x 2>/dev/null | head -n 1)"
if [ -z "$node" ]; then
  echo "pinned node binary not found in runfiles" >&2
  exit 1
fi

work="$TEST_TMPDIR/flat"
mkdir -p "$work"
for f in model_viewer.js model_scene.js model_viewer_test.mjs three.module.min.js three.core.min.js STLLoader.js OrbitControls.js; do
  cp "$pkg/$f" "$work/$f"
done
cp "$root"/leaflab/models/leaflab-*.stl "$work/"
printf '{"type":"module"}\n' > "$work/package.json"

cd "$work"
"$node" model_viewer_test.mjs
