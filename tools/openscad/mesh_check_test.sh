#!/bin/bash
# Runs mesh_check_test.mjs with the pinned node binary.
set -euo pipefail

node="$(find -L "$TEST_SRCDIR" -type f -name node -perm -u+x 2>/dev/null | head -n 1)"
if [ -z "$node" ]; then
  echo "pinned node binary not found in runfiles" >&2
  exit 1
fi

"$node" --test-reporter=spec "$TEST_SRCDIR/$TEST_WORKSPACE/tools/openscad/mesh_check_test.mjs"
