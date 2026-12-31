#!/usr/bin/env python3
"""Generate the USB flash set for an esp32_firmware() target.

Usage:
  flash_set.py --out-dir DIR --chip CHIP --flash-size SIZE \
      --part NAME=OFFSET=SRC [--part ...]

Every part is copied to DIR/<name>.bin except "app", whose file is the
build's unsigned image and is only described in DIR/flash_set.json.
"""

import argparse
import sys

PART_NAMES = ("bootloader", "partitions", "otadata", "app")
FLASH_SET_MANIFEST = "flash_set.json"


def parse_part(spec):
    """Parse NAME=OFFSET=SRC into a (name, offset, src) tuple."""
    name, offset, src = spec.split("=", 2)
    return (name, offset, src)


def write_flash_set(out_dir, chip, flash_size, parts):
    """Write the non-app part files and flash_set.json into out_dir."""
    # TODO(implementation): reject identity/missing parts, copy binaries,
    # and record offset/size/sha256 for every part.
    raise NotImplementedError("flash_set generation is not implemented")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out-dir", required=True)
    parser.add_argument("--chip", required=True)
    parser.add_argument("--flash-size", required=True)
    parser.add_argument("--part", action="append", required=True, metavar="NAME=OFFSET=SRC")
    args = parser.parse_args(argv)
    write_flash_set(
        args.out_dir,
        args.chip,
        args.flash_size,
        [parse_part(spec) for spec in args.part],
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
