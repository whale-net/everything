#!/bin/bash
# Runs the voiceassets ES module tests with the pinned node binary against a
# flat copy of the modules and test files.
set -euo pipefail

root="$TEST_SRCDIR/$TEST_WORKSPACE"
pkg="$root/whagent_net/ui/voiceassets"

node="$(find -L "$TEST_SRCDIR" -type f -name node -perm -u+x 2>/dev/null | head -n 1)"
if [ -z "$node" ]; then
  echo "pinned node binary not found in runfiles" >&2
  exit 1
fi

work="$TEST_TMPDIR/flat"
mkdir -p "$work"
for f in audio_store.js auto_stop.js auto_stop_test.mjs level_source.js player.js read_aloud.js recorder.js signout.js voice_prefs.js audio_store_test.mjs player_test.mjs read_aloud_test.mjs recorder_test.mjs signout_test.mjs fake_indexeddb.mjs; do
  cp "$pkg/$f" "$work/$f"
done
printf '{"type":"module"}\n' > "$work/package.json"

cd "$work"
"$node" audio_store_test.mjs
"$node" auto_stop_test.mjs
"$node" player_test.mjs
"$node" read_aloud_test.mjs
"$node" recorder_test.mjs
"$node" signout_test.mjs
