"""Generate engine-manifest.json from the link map and the version lock."""

import argparse
import fnmatch
import hashlib
import json
import re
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
MANIFEST_COMPONENT_FIELDS = REQUIRED_COMPONENT_FIELDS
LINK_MAP_ARCHIVE_RE = re.compile(r"(\S+?\.a)\(")
SHA256_RE = re.compile(r"^[0-9a-f]{64}$")


def load_lock(path: Path) -> dict:
    """Read the pinned version lock."""
    with path.open() as fh:
        return json.load(fh)


def parse_link_map(path: Path) -> list[str]:
    """Return archive paths linked into the engine from an Emscripten link map."""
    text = Path(path).read_text()
    archives = {match.group(1) for match in LINK_MAP_ARCHIVE_RE.finditer(text)}
    return sorted(archives)


def _archive_matches(archive: str, component: dict) -> bool:
    name = Path(archive).name
    for pattern in component.get("archives", []):
        if name == pattern or fnmatch.fnmatch(name, pattern):
            return True
    return False


def _component_errors(component: dict) -> list[str]:
    errors = []
    label = component.get("name", "<unnamed>")
    for field in REQUIRED_COMPONENT_FIELDS:
        value = component.get(field)
        if not isinstance(value, str) or not value.strip():
            errors.append(f"component {label}: missing required field {field}")
    sha = component.get("source_sha256")
    if isinstance(sha, str) and sha and not SHA256_RE.match(sha):
        errors.append(f"component {label}: source_sha256 is not a sha256 digest")
    return errors


def check_components(
    linked_archives: list[str],
    components: list[dict],
    engine_dir: Path | None = None,
    sources_dir: Path | None = None,
) -> list[str]:
    """Return errors for linked archives missing a manifest component or fields."""
    errors: list[str] = []
    for component in components:
        errors.extend(_component_errors(component))

    for archive in linked_archives:
        matches = [c for c in components if _archive_matches(archive, c)]
        if not matches:
            errors.append(
                f"linked archive has no manifest component: {Path(archive).name}"
            )
        elif len(matches) > 1:
            names = ", ".join(c.get("name", "<unnamed>") for c in matches)
            errors.append(
                f"linked archive {Path(archive).name} matches multiple components: {names}"
            )

    if engine_dir is not None:
        for component in components:
            licence_file = component.get("licence_file")
            if not isinstance(licence_file, str) or not licence_file.strip():
                continue
            path = Path(engine_dir) / licence_file
            if not path.is_file():
                errors.append(
                    f"component {component.get('name', '<unnamed>')}: missing licence text {licence_file}"
                )
            elif path.stat().st_size == 0:
                errors.append(
                    f"component {component.get('name', '<unnamed>')}: empty licence text {licence_file}"
                )

    if sources_dir is not None:
        seen: dict[str, str] = {}
        for component in components:
            source_file = component.get("source_file")
            source_sha = component.get("source_sha256")
            if not source_file or not source_sha:
                continue
            if source_file in seen:
                if seen[source_file] != source_sha:
                    errors.append(
                        f"component {component.get('name', '<unnamed>')}: inconsistent source_sha256 for {source_file}"
                    )
                continue
            seen[source_file] = source_sha
            path = Path(sources_dir) / source_file
            if not path.is_file():
                errors.append(f"missing source archive: {source_file}")
                continue
            actual = file_sha256(path)
            if actual != source_sha:
                errors.append(
                    f"checksum mismatch for source archive {source_file}: expected {source_sha}, got {actual}"
                )
    return errors


def file_sha256(path: Path) -> str:
    """Return the hex sha256 digest of a file."""
    digest = hashlib.sha256()
    with Path(path).open("rb") as fh:
        for chunk in iter(lambda: fh.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def manifest_component(component: dict) -> dict:
    """Project a lock component onto the published manifest fields."""
    return {field: component[field] for field in MANIFEST_COMPONENT_FIELDS}


def build_manifest(
    lock: dict,
    engine_dir: Path,
    components: list[dict],
    source_archive: Path | None = None,
    source_url: str | None = None,
) -> dict:
    """Assemble the manifest dict for the engine output directory."""
    engine_dir = Path(engine_dir)
    engine_files = []
    for name in lock.get("engine_files", ENGINE_FILES):
        path = engine_dir / name
        if not path.is_file():
            raise FileNotFoundError(f"engine file missing: {name}")
        engine_files.append({"name": name, "sha256": file_sha256(path)})

    source = {
        "name": source_archive.name if source_archive else lock.get("source_archive_name"),
        "sha256": file_sha256(source_archive) if source_archive else lock.get("source_archive_sha256"),
        "url": source_url,
    }
    return {
        "openscad_version": lock["openscad_version"],
        "engine_files": engine_files,
        "source_archive": source,
        "components": [
            manifest_component(c) for c in sorted(components, key=lambda c: c["name"].lower())
        ],
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--lock", default="versions.lock", type=Path)
    parser.add_argument("--link-map", required=True, type=Path)
    parser.add_argument("--engine-dir", required=True, type=Path)
    parser.add_argument("--components", type=Path)
    parser.add_argument("--sources-dir", type=Path)
    parser.add_argument("--source-archive", type=Path)
    parser.add_argument("--revision", default="local")
    parser.add_argument("--source-url")
    parser.add_argument("--out", default=MANIFEST_NAME, type=Path)
    args = parser.parse_args(argv)

    lock = load_lock(args.lock)
    if args.components:
        with args.components.open() as fh:
            components = json.load(fh)
    else:
        components = lock["components"]
    linked = parse_link_map(args.link_map)
    errors = check_components(
        linked, components, engine_dir=args.engine_dir, sources_dir=args.sources_dir
    )
    if errors:
        for err in errors:
            print(err, file=sys.stderr)
        return 1

    source_url = args.source_url
    if source_url is None:
        template = lock["source_archive_url_template"]
        source_url = template.format(
            version=lock["openscad_version"], revision=args.revision
        )
    try:
        manifest = build_manifest(
            lock,
            args.engine_dir,
            components,
            source_archive=args.source_archive,
            source_url=source_url,
        )
    except FileNotFoundError as err:
        print(err, file=sys.stderr)
        return 1
    args.out.write_text(json.dumps(manifest, indent=2) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
