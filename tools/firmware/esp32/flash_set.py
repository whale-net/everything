#!/usr/bin/env python3
"""Generate the USB flash set for an esp32_firmware() target.

Usage:
  flash_set.py --out-dir DIR --chip CHIP --flash-size SIZE \
      --part NAME=OFFSET=SRC [--part ...]

Every part is copied to DIR/<name>.bin except "app", whose file is the
build's unsigned image and is only described in DIR/flash_set.json.
"""

import argparse
import hashlib
import json
import os
import shutil
import sys

PART_NAMES = ("bootloader", "partitions", "otadata", "app")
FLASH_SET_MANIFEST = "flash_set.json"
FORBIDDEN_PART_NAMES = ("identity",)


def parse_part(spec):
    """Parse NAME=OFFSET=SRC into a (name, offset, src) tuple."""
    name, offset, src = spec.split("=", 2)
    return (name, offset, src)


def _sha256(path):
    h = hashlib.sha256()
    size = 0
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
            size += len(chunk)
    return h.hexdigest(), size


def write_flash_set(out_dir, chip, flash_size, parts):
    """Write the non-app part files and flash_set.json into out_dir."""
    by_name = {}
    for name, offset, src in parts:
        if name in FORBIDDEN_PART_NAMES:
            raise ValueError(f"flash set must never include the {name} partition")
        if name not in PART_NAMES:
            raise ValueError(f"unknown flash set part {name!r}")
        if name in by_name:
            raise ValueError(f"duplicate flash set part {name!r}")
        if not os.path.isfile(src):
            raise ValueError(f"flash set part {name!r} source {src!r} does not exist")
        by_name[name] = (int(offset, 0), src)

    missing = [n for n in PART_NAMES if n not in by_name]
    if missing:
        raise ValueError(f"incomplete flash set: missing {', '.join(missing)}")

    os.makedirs(out_dir, exist_ok=True)
    manifest_parts = []
    for name in PART_NAMES:
        offset, src = by_name[name]
        digest, size = _sha256(src)
        if name != "app":
            shutil.copyfile(src, os.path.join(out_dir, name + ".bin"))
        manifest_parts.append({
            "name": name,
            "offset": offset,
            "size": size,
            "sha256": digest,
        })

    manifest = {
        "chip": chip,
        "flash_size": flash_size,
        "parts": manifest_parts,
    }
    with open(os.path.join(out_dir, FLASH_SET_MANIFEST), "w") as f:
        json.dump(manifest, f, indent=2)
        f.write("\n")
    return manifest


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out-dir", required=True)
    parser.add_argument("--chip", required=True)
    parser.add_argument("--flash-size", required=True)
    parser.add_argument("--part", action="append", required=True, metavar="NAME=OFFSET=SRC")
    args = parser.parse_args(argv)
    try:
        write_flash_set(
            args.out_dir,
            args.chip,
            args.flash_size,
            [parse_part(spec) for spec in args.part],
        )
    except ValueError as e:
        print(f"flash_set: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
