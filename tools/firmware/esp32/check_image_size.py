#!/usr/bin/env python3
"""Fail if a firmware image does not fit in one OTA app slot.

Usage: check_image_size.py IMAGE MAX_BYTES
"""

import os
import sys


def main(argv: list[str]) -> int:
    if len(argv) != 3:
        print("usage: check_image_size.py IMAGE MAX_BYTES", file=sys.stderr)
        return 2
    image, limit = argv[1], int(argv[2], 0)
    size = os.path.getsize(image)
    if size > limit:
        print(
            f"ERROR: {image} is {size} bytes, over the {limit} (0x{limit:X})-byte "
            f"OTA slot by {size - limit} bytes; it could not be installed over the air.",
            file=sys.stderr,
        )
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
