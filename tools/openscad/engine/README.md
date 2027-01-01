# Browser OpenSCAD engine build

Builds the project's single-threaded WebAssembly OpenSCAD for a browser web
worker from `OPENSCAD_VERSION` in `MODULE.bazel`, and publishes it with its
manifest, licence bundle and complete corresponding source.

## Contents

- `versions.lock` — pinned toolchain, Emscripten, source and library digests.
- `Dockerfile` — pinned build container.
- `build.sh` — build recipe producing `openscad.js`, `openscad.wasm`,
  `engine-manifest.json`, `engine-licences.tar.gz` and the source archive.
- `make_manifest.py` — generates `engine-manifest.json` from the link map.
- `../../.github/workflows/openscad-engine.yml` — manual dry-run/publish
  workflow.

## Rebuild procedure

TODO: Implementation lane.

## Publish procedure

TODO: Implementation lane.

## Re-pinning

TODO: Implementation lane.

## Measured build cost

TODO: Implementation lane (duration, output sizes, peak memory).

## Safety notes

TODO: Implementation lane (safe-to-leave-unmerged version bump, never delete
or edit an engine release while any LeafLab release ships it, checksum
verification, and the App Registry archive workflow tag check).
