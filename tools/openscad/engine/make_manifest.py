"""Generate engine-manifest.json from the link map and the version lock."""

import argparse
import json
import sys
from pathlib import Path

MANIFEST_NAME = "engine-manifest.json"
ENGINE_FILES = ("openscad.js", "openscad.wasm")
REQUIRED_COMPONENT_FIELDS = (
    "name",
    "version",
    "licence",
    "copyright",
    "licence_file",
    "source_sha256",
    "kind",
)


def load_lock(path: Path) -> dict:
    """Read the pinned version lock."""
    with path.open() as fh:
        return json.load(fh)


def parse_link_map(path: Path) -> list[str]:
    """Return archive paths linked into the engine from an Emscripten link map."""
    raise NotImplementedError("scaffold: implemented in the Implementation lane")


def check_components(linked_archives: list[str], components: list[dict]) -> list[str]:
    """Return errors for linked archives missing a manifest component or fields."""
    raise NotImplementedError("scaffold: implemented in the Implementation lane")


def file_sha256(path: Path) -> str:
    """Return the hex sha256 digest of a file."""
    raise NotImplementedError("scaffold: implemented in the Implementation lane")


def build_manifest(lock: dict, engine_dir: Path, components: list[dict]) -> dict:
    """Assemble the manifest dict for the engine output directory."""
    raise NotImplementedError("scaffold: implemented in the Implementation lane")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--lock", default="versions.lock", type=Path)
    parser.add_argument("--link-map", required=True, type=Path)
    parser.add_argument("--engine-dir", required=True, type=Path)
    parser.add_argument("--components", required=True, type=Path)
    parser.add_argument("--out", default=MANIFEST_NAME, type=Path)
    args = parser.parse_args(argv)

    lock = load_lock(args.lock)
    linked = parse_link_map(args.link_map)
    with args.components.open() as fh:
        components = json.load(fh)
    errors = check_components(linked, components)
    if errors:
        for err in errors:
            print(err, file=sys.stderr)
        return 1
    manifest = build_manifest(lock, args.engine_dir, components)
    args.out.write_text(json.dumps(manifest, indent=2) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
