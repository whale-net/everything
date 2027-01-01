#!/bin/bash
# The rewritten three.js addon modules must import each other from one flat
# asset directory with no import map and no bare 'three' specifier.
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
for f in three.module.min.js three.core.min.js STLLoader.js OrbitControls.js; do
  cp "$pkg/$f" "$work/$f"
done
printf '{"type":"module"}\n' > "$work/package.json"

cat > "$work/check.mjs" <<'EOF'
const stl = await import('./STLLoader.js');
const orbit = await import('./OrbitControls.js');
if (typeof stl.STLLoader !== 'function') {
  console.error('STLLoader export missing');
  process.exit(1);
}
if (typeof orbit.OrbitControls !== 'function') {
  console.error('OrbitControls export missing');
  process.exit(1);
}
EOF

cd "$work"
"$node" check.mjs
