# Browser OpenSCAD engine build

Builds the project's single-threaded WebAssembly OpenSCAD for a browser web
worker from `OPENSCAD_VERSION` in `MODULE.bazel`, and publishes it with its
manifest, licence bundle and complete corresponding source.

## Contents

- `versions.lock` — pinned OpenSCAD version, upstream source archives and
  sha256 digests (each with an optional `mirrors` list `build.sh` falls back to
  when the primary URL is unreachable; every download is sha256-checked),
  toolchain image digest, Emscripten version, and the metadata
  (version, SPDX licence, copyright, licence file, source sha256, kind,
  archive patterns) of every linked component.
- `Dockerfile` — pinned build container. It starts from the digest-pinned
  `openscad/wasm-base` toolchain image (Emscripten 4.0.10), removes its
  prebuilt third-party libraries, and rebuilds every linked library from the
  sha256-verified source tarballs in the build context. Only the Emscripten
  4.0.10 system runtime (musl libc, compiler-rt, libc++, libc++abi, libunwind,
  dlmalloc) comes from the pinned toolchain image; its sources are in the
  source archive.
- `build.sh` — verifies `versions.lock` against `MODULE.bazel`, fetches and
  verifies every pinned upstream source, extracts licence texts, builds the
  container image, derives `engine-manifest.json` from the Emscripten link map,
  and writes `engine-licences.tar.gz` and `openscad-source.tar.gz`.
- `make_manifest.py` — generates `engine-manifest.json`. It parses the
  wasm-ld link map and fails on a linked archive with no manifest component,
  a component with a missing required field, a missing or empty licence text,
  an unlisted linked archive, or a source archive checksum mismatch.
- `patches/openscad-browser-engine.patch` — sets the web-worker link options:
  `-sDYNAMIC_EXECUTION=0` (no eval or `new Function`), a stated 2 GiB memory
  maximum (`-sMAXIMUM_MEMORY=2147483648`, growth on), and the link map path.
  The stock Emscripten web branch already produces an ES module factory
  (`-sEXPORT_ES6=1 -sMODULARIZE=1 -sEXPORT_NAME=OpenSCAD`) for
  `ENVIRONMENT=web,worker` with a separate `openscad.wasm` located by the
  caller's `locateFile`, exports `FS`, `callMain` and `ENV`/`PATH`, and calls
  `Module.onExit(code)` / `Module.onAbort(what)` when the runtime exits or
  aborts. There are no pthreads or SharedArrayBuffer use.
- `emscripten-crossfile.meson` — meson cross file for the GLib WASM build.
- `licenses/` — checked-in texts that are not extracted from an upstream
  source archive (GPL-3.0, the engine notice, the dlmalloc notice).
- `../../.github/workflows/openscad-engine.yml` — manual dry-run/publish
  workflow.

The build omits the GUI and OpenGL/OpenCSG stack, Cairo, mimalloc, and lib3mf
(the build uses its dummy 3MF importer/exporter). CGAL is kept: OpenSCAD
2026.11-RC1 fails to compile with `ENABLE_CGAL=OFF` (`Polygon2d::tessellate`
returns a `PolySet` with no matching constructor), so CGAL, GMP and MPFR remain
linked even though Manifold is the active geometry backend.

## Rebuild procedure

Prerequisites: Docker, python3, tar, gzip, and network access for the first
build (or a local cache / the extracted source archive).

```bash
ENGINE_REVISION=<next revision> tools/openscad/engine/build.sh
```

`build.sh` checks that `versions.lock`'s `openscad_version` equals
`OPENSCAD_VERSION` in `MODULE.bazel`, downloads each source into
`${OPENSCAD_ENGINE_SOURCE_CACHE:-~/.cache/openscad-engine/sources}` and
verifies its sha256, then builds the image with every digest passed from
`versions.lock`. Outputs land in `tools/openscad/engine/out/`:

- `openscad.js`, `openscad.wasm` (and the non-published
  `openscad.wasm.map` used to derive the manifest)
- `engine-manifest.json`
- `engine-licences.tar.gz`
- `openscad-source.tar.gz`

The source archive contains every pinned source tarball, all licence texts,
the patch, the build scripts, and the container definition. To rebuild from
the archive alone with no network access:

```bash
tar xzf openscad-source.tar.gz
cd openscad-engine-<version>-source
ENGINE_REVISION=<next revision> ./build.sh
```

This uses the `sources/` directory shipped inside the archive and needs only
the digest-pinned toolchain image present in the local Docker image cache
(`docker pull openscad/wasm-base@sha256:f73d33d5f2fd4c7ae4d3aaacb1e2e2deb193b878b38bb80c8235c933ac340c66`).
The archive's `build.sh` still writes to its own `out/`.

## Publish procedure

The workflow is `workflow_dispatch` only. `contents: write` exists only on the
publish job, and publish runs only when `dry-run` is explicitly `false`.

1. Run a dry run (uploads workflow artifacts only, creates no release):

   ```bash
   gh workflow run openscad-engine.yml -f revision=<next revision> -f dry-run=true
   ```

   Check the `openscad-engine` artifact contains all five files and inspect
   `engine-manifest.json`.

2. Run the publish with a new, unused revision number:

   ```bash
   gh workflow run openscad-engine.yml -f revision=<next revision> -f dry-run=false
   ```

   The workflow refuses if tag `openscad-engine-<openscad version>-<revision>`
   or a release for it already exists. It creates a draft release with
   `openscad.js`, `openscad.wasm`, `engine-manifest.json`,
   `engine-licences.tar.gz` and `openscad-source.tar.gz`, then changes the
   same draft to public (`--draft=false --latest=false`). The source is
   therefore uploaded before the engine is public, and nothing is ever
   overwritten (`--clobber` is not used).

3. Signed out of GitHub, open the release
   `openscad-engine-<openscad version>-<revision>` and confirm
   `openscad-source.tar.gz` downloads at no charge.

Never delete or edit an engine release, its tag, or its source archive while
any LeafLab release containing that engine is distributed: the release is the
project-controlled source download location beside the engine's licence
notice and in the app image.

### Verifying checksums

```bash
gh release download openscad-engine-<version>-<revision> -D engine
cd engine
sha256sum openscad.js openscad.wasm openscad-source.tar.gz engine-licences.tar.gz
```

Compare the `openscad.js` and `openscad.wasm` digests with `engine_files[]` in
`engine-manifest.json`, and the `openscad-source.tar.gz` digest with
`source_archive.sha256` in the manifest. Each manifest component's
`source_sha256` matches the corresponding tarball in the source archive;
`tar tzf openscad-source.tar.gz` lists them under `sources/`. The manifest's
`source_archive.url` is the download URL used by the app image's SOURCE file.

## Re-pinning

Bumping `OPENSCAD_VERSION` in `MODULE.bazel` (for example via Renovate) does
not publish or change any engine: the browser engine is built only by this
manual workflow and consumed only at a revision pinned by release tag and
sha256. Leaving an OpenSCAD version bump unmerged is safe; nothing served to
users follows the bump until an engine release is built and the pinning change
is merged.

To re-pin:

1. Update `versions.lock`: `openscad_version`, the OpenSCAD source entry's
   `file`/`url`/`sha256`, the OpenSCAD component's `version`,
   `licence_source.path`, and any changed component pins (recompute sha256
   from the pinned tarballs).
2. Refresh `patches/openscad-browser-engine.patch` against the new
   `CMakeLists.txt` if its wasm link-options block moved, and update
   `Dockerfile` tarball names if a component version changed.
3. Run `build.sh` locally, check that the link map adds no unlisted archive
   (the manifest generator fails if it does), and smoke-test the outputs.
4. Publish with a new engine revision as above, then update the engine pin
   and sha256 values in `MODULE.bazel`.

## Measured build cost

Measured on a 16-core x86_64 host with Docker BuildKit:

- Full rebuild from source with a cold Docker layer cache: about 17 minutes
  (dependency stages about 8 minutes, OpenSCAD compile and link 371 s,
  image export 137 s, source archive/context preparation about 1 minute).
  With the dependency stages cached, a rebuild takes 46 s.
- Output sizes: `openscad.js` 92,318 bytes, `openscad.wasm` 9,227,561 bytes,
  `engine-manifest.json` 9,196 bytes, `engine-licences.tar.gz` 74,254 bytes,
  `openscad-source.tar.gz` 352,238,781 bytes.
- Peak memory: the `wasm-opt -O3` link step peaked at 403,176 KiB RSS
  (about 394 MiB); dependency build-step containers sampled under 200 MiB
  each.

## Safety notes

- The engine is distributed under GPL-3.0-or-later with NO WARRANTY;
  `engine-licences.tar.gz` contains the GPL-3.0 text
  (`licences/GPL-3.0.txt`), the engine notice, OpenSCAD's GPL-2.0-or-later
  licence with the CGAL exception (`licences/openscad-COPYING.txt`), and every
  linked component's notice and licence.
- An engine is never public without its source: the source archive is
  uploaded to the same draft release before the release is made public, and
  publishing refuses any existing tag or release and never uses `--clobber`.
- App Registry archive workflow check: per
  `tools/app_registry/architecture/24-artifact-archive-lifecycle.md`, archive
  evaluation and `ArchiveExecutionWorkflow` operate only on `artifact` rows
  registered through the release/App Registry pipeline (their immutable
  digests and build identities). They do not scan GitHub Releases or tags;
  the legacy `.github/workflows/cleanup-releases.yml` delete path is retired.
  This workflow creates a plain GitHub Release (`openscad-engine-<version>-<revision>`)
  in this repository with no `release_app`/artifact registry row, so the App
  Registry archive workflow cannot pick these tags up. Releases created with
  the workflow's `GITHUB_TOKEN` also do not trigger downstream workflows.
