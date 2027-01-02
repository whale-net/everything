#!/bin/bash
# Runs model_scene_test.mjs with the pinned node binary against the vendored
# three.js build.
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
for f in model_scene.js model_scene_test.mjs three.module.min.js three.core.min.js; do
  cp "$pkg/$f" "$work/$f"
done
printf '{"type":"module"}\n' > "$work/package.json"

cd "$work"
"$node" model_scene_test.mjs
