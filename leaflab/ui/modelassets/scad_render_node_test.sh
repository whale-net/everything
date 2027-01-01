#!/bin/bash
# Runs the renderer and OpenSCAD worker Node tests against a flat copy of the
# two browser modules.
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
for f in model_renderer.js model_renderer_test.mjs openscad_worker.js openscad_worker_test.mjs; do
  cp "$pkg/$f" "$work/$f"
done
printf '{"type":"module"}\n' > "$work/package.json"

cd "$work"
"$node" openscad_worker_test.mjs
"$node" model_renderer_test.mjs
