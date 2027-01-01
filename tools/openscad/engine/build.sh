#!/usr/bin/env bash
# Builds a single-threaded WebAssembly OpenSCAD for a browser web worker from
# pinned sources, then emits the manifest, licence bundle and source archive.
#
# Usage: build.sh [--revision N] [--out DIR]
# Engine revision N is the release revision number used in the manifest's
# source download URL. OUT_DIR defaults to tools/openscad/engine/out.
set -euo pipefail

ENGINE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REVISION="${ENGINE_REVISION:-local}"
OUT_DIR="${OUT_DIR:-$ENGINE_DIR/out}"

while [ $# -gt 0 ]; do
  case "$1" in
    --revision) REVISION="$2"; shift 2 ;;
    --out) OUT_DIR="$2"; shift 2 ;;
    -h|--help) sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

if ! [[ "$REVISION" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "invalid engine revision: $REVISION" >&2
  exit 2
fi

for tool in docker python3 sha256sum tar gzip; do
  command -v "$tool" >/dev/null || { echo "missing required tool: $tool" >&2; exit 1; }
done

LOCK="$ENGINE_DIR/versions.lock"
VERSION="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["openscad_version"])' "$LOCK")"

# The recipe must build the source version the repository currently pins.
MODULE_BAZEL="$ENGINE_DIR/../../../MODULE.bazel"
if [ -f "$MODULE_BAZEL" ]; then
  PINNED="$(sed -n -E 's/^OPENSCAD_VERSION[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' "$MODULE_BAZEL" | head -1)"
  if [ -n "$PINNED" ] && [ "$PINNED" != "$VERSION" ]; then
    echo "versions.lock openscad_version=$VERSION does not match MODULE.bazel OPENSCAD_VERSION=$PINNED" >&2
    exit 1
  fi
fi

# Prefer sources/ shipped in an extracted source archive so rebuilds can run
# without network access; otherwise use a per-user source cache.
if [ -d "$ENGINE_DIR/sources" ]; then
  SOURCE_CACHE="$ENGINE_DIR/sources"
else
  SOURCE_CACHE="${OPENSCAD_ENGINE_SOURCE_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/openscad-engine/sources}"
fi
mkdir -p "$SOURCE_CACHE" "$OUT_DIR"

# Download and verify every pinned upstream source.
mapfile -t SOURCE_ROWS < <(python3 -c '
import json, sys
lock = json.load(open(sys.argv[1]))
for s in lock["sources"]:
    print(s["file"], s["sha256"], s["url"], *s.get("mirrors", []))
' "$LOCK")

for row in "${SOURCE_ROWS[@]}"; do
  read -r file sha url_list <<<"$row"
  dest="$SOURCE_CACHE/$file"
  if [ ! -f "$dest" ]; then
    echo "fetching $file" >&2
    fetched=0
    for url in $url_list; do
      if curl -fsSL --retry 2 --max-time 300 -o "$dest.part" "$url"; then
        fetched=1
        break
      fi
      echo "fetch failed from $url" >&2
    done
    if [ "$fetched" -ne 1 ]; then
      echo "could not fetch $file from any mirror" >&2
      rm -f "$dest.part"
      exit 1
    fi
    mv "$dest.part" "$dest"
  fi
  actual="$(sha256sum "$dest" | awk '{print $1}')"
  if [ "$actual" != "$sha" ]; then
    echo "checksum mismatch for $file: expected $sha, got $actual" >&2
    exit 1
  fi
done

CONTEXT_DIR="$OUT_DIR/.build-context"
rm -rf "$CONTEXT_DIR"
mkdir -p "$CONTEXT_DIR/sources" "$CONTEXT_DIR/patches" "$CONTEXT_DIR/licenses" "$CONTEXT_DIR/licences"

cp "$ENGINE_DIR/Dockerfile" "$ENGINE_DIR/build.sh" "$ENGINE_DIR/versions.lock" \
   "$ENGINE_DIR/make_manifest.py" "$ENGINE_DIR/make_manifest_test.py" \
   "$ENGINE_DIR/emscripten-crossfile.meson" "$CONTEXT_DIR/"
cp "$ENGINE_DIR/patches/"* "$CONTEXT_DIR/patches/"
cp "$ENGINE_DIR/licenses/"* "$CONTEXT_DIR/licenses/"
for entry in "${SOURCE_ROWS[@]}"; do
  read -r file _rest <<<"$entry"
  if ! cp -l "$SOURCE_CACHE/$file" "$CONTEXT_DIR/sources/$file" 2>/dev/null; then
    cp "$SOURCE_CACHE/$file" "$CONTEXT_DIR/sources/$file"
  fi
done

# Extract each component's licence notice from its pinned source archive.
python3 - "$LOCK" "$CONTEXT_DIR" "$ENGINE_DIR" <<'PY'
import json, shutil, sys, tarfile
from pathlib import Path

lock = json.load(open(sys.argv[1]))
context = Path(sys.argv[2])
engine = Path(sys.argv[3])
for component in lock["components"]:
    target = context / component["licence_file"]
    target.parent.mkdir(parents=True, exist_ok=True)
    source = component["licence_source"]
    if "repo_file" in source:
        shutil.copyfile(engine / source["repo_file"], target)
    else:
        archive = context / "sources" / source["archive"]
        with tarfile.open(archive) as tf:
            member = tf.getmember(source["path"])
            with tf.extractfile(member) as src, target.open("wb") as dst:
                shutil.copyfileobj(src, dst)
    if target.stat().st_size == 0:
        raise SystemExit(f"empty licence text for {component['name']}")
PY
# Include checked-in licence texts (GPL-3.0, engine notice, dlmalloc notice).
cp "$ENGINE_DIR/licenses/"* "$CONTEXT_DIR/licences/"

# Source archive: pinned sources, licences, patches, build scripts/container.
STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT
SRC_ROOT="$STAGE_DIR/openscad-engine-${VERSION}-source"
mkdir -p "$SRC_ROOT"
cp -a "$CONTEXT_DIR/." "$SRC_ROOT/"
tar --sort=name --mtime='@0' --owner=0 --group=0 --numeric-owner \
    -C "$STAGE_DIR" -cf - "openscad-engine-${VERSION}-source" \
  | gzip -n -9 > "$OUT_DIR/openscad-source.tar.gz"

# Build the engine image, passing every pinned digest from versions.lock.
declare -A LOCK_SHA
while read -r name file sha; do
  LOCK_SHA["$file"]="$sha"
done < <(python3 -c '
import json, sys
for s in json.load(open(sys.argv[1]))["sources"]:
    print(s["name"], s["file"], s["sha256"])
' "$LOCK")

arg_for() {
  local source_name="$1"
  local file
  file="$(python3 -c '
import json, sys
lock = json.load(open(sys.argv[1]))
print(next(s["file"] for s in lock["sources"] if s["name"] == sys.argv[2]))
' "$LOCK" "$source_name")"
  echo "${LOCK_SHA[$file]}"
}

TOOLCHAIN_IMAGE="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["toolchain_image"])' "$LOCK")"
BUILD_ARGS=(
  --build-arg "TOOLCHAIN_IMAGE=$TOOLCHAIN_IMAGE"
  --build-arg "OPENSCAD_SHA256=$(arg_for openscad)"
  --build-arg "BOOST_SHA256=$(arg_for boost)"
  --build-arg "ZLIB_SHA256=$(arg_for zlib)"
  --build-arg "GMP_SHA256=$(arg_for gmp)"
  --build-arg "MPFR_SHA256=$(arg_for mpfr)"
  --build-arg "CGAL_SHA256=$(arg_for cgal)"
  --build-arg "EIGEN_SHA256=$(arg_for eigen)"
  --build-arg "LIBFFI_SHA256=$(arg_for libffi)"
  --build-arg "GLIB_SHA256=$(arg_for glib)"
  --build-arg "GVDB_SHA256=$(arg_for gvdb)"
  --build-arg "PROXY_LIBINTL_SHA256=$(arg_for proxy-libintl)"
  --build-arg "LIBZIP_SHA256=$(arg_for libzip)"
  --build-arg "LIBXML2_SHA256=$(arg_for libxml2)"
  --build-arg "FREETYPE_SHA256=$(arg_for freetype)"
  --build-arg "FONTCONFIG_SHA256=$(arg_for fontconfig)"
  --build-arg "HARFBUZZ_SHA256=$(arg_for harfbuzz)"
  --build-arg "DOUBLECONVERSION_SHA256=$(arg_for doubleconversion)"
)

IMAGE="openscad-engine-builder:${VERSION}"
docker build --platform linux/amd64 \
  "${BUILD_ARGS[@]}" \
  -f "$CONTEXT_DIR/Dockerfile" \
  -t "$IMAGE" \
  "$CONTEXT_DIR"

# Extract the built engine files from the final image.
docker run --rm --platform linux/amd64 --entrypoint tar "$IMAGE" \
  -C /out -cf - . | tar -xf - -C "$OUT_DIR"

for f in openscad.js openscad.wasm openscad.wasm.map; do
  [ -s "$OUT_DIR/$f" ] || { echo "build did not produce $f" >&2; exit 1; }
done

rm -rf "$OUT_DIR/licences"
cp -a "$CONTEXT_DIR/licences" "$OUT_DIR/licences"

python3 "$ENGINE_DIR/make_manifest.py" \
  --lock "$LOCK" \
  --link-map "$OUT_DIR/openscad.wasm.map" \
  --engine-dir "$OUT_DIR" \
  --source-archive "$OUT_DIR/openscad-source.tar.gz" \
  --revision "$REVISION" \
  --sources-dir "$SOURCE_CACHE" \
  --out "$OUT_DIR/engine-manifest.json"

tar --sort=name --mtime='@0' --owner=0 --group=0 --numeric-owner \
    -C "$OUT_DIR" -cf - licences \
  | gzip -n -9 > "$OUT_DIR/engine-licences.tar.gz"

ls -l "$OUT_DIR/openscad.js" "$OUT_DIR/openscad.wasm" \
       "$OUT_DIR/engine-manifest.json" "$OUT_DIR/engine-licences.tar.gz" \
       "$OUT_DIR/openscad-source.tar.gz"
