#!/usr/bin/env python3
"""Write the initial identity partition image (0x20000 bytes) for a new board.

Holds the sticker SoftAP password and the anti-rollback high-water mark. The
device key is NOT generated here; the board creates it on first enrolment.

Usage: identity_image.py OUT_PATH [--sticker-password PW] [--rollback-mark N]
"""

import argparse
import importlib.util
import os
import secrets
import string
import sys

IDENTITY_SIZE = 0x20000
NAMESPACE = "identity"
_ALPHABET = string.ascii_uppercase + string.digits


def _load_nvs():
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "provision.py")
    spec = importlib.util.spec_from_file_location("provision", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def make_identity_image(sticker_password: str, rollback_mark: int) -> bytes:
    page = _load_nvs().make_nvs_partition(
        NAMESPACE,
        {"sticker_pw": sticker_password, "ar_mark": str(rollback_mark)},
    )
    return page.ljust(IDENTITY_SIZE, b"\xff")


def main() -> None:
    p = argparse.ArgumentParser()
    p.add_argument("out")
    p.add_argument("--sticker-password")
    p.add_argument("--rollback-mark", type=int, default=0)
    args = p.parse_args()
    pw = args.sticker_password or "".join(secrets.choice(_ALPHABET) for _ in range(10))
    with open(args.out, "wb") as f:
        f.write(make_identity_image(pw, args.rollback_mark))
    print(f"Identity image written. Sticker SoftAP password: {pw}", file=sys.stderr)


if __name__ == "__main__":
    main()
