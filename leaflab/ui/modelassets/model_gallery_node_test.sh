#!/bin/bash
# Runs model_gallery_test.mjs with the pinned node binary against a flat copy
# of model_gallery.js and model_scene.js.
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
for f in model_gallery.js model_scene.js model_gallery_test.mjs; do
  cp "$pkg/$f" "$work/$f"
done
printf '{"type":"module"}\n' > "$work/package.json"

cd "$work"
"$node" model_gallery_test.mjs
