#!/usr/bin/env python3
"""Trust-anchor marker: shared by the release build and the firmware cross-check.

Mirrors firmware/network/trust_anchor_marker.cc. Roots are read from the
PEM literals in trust_anchors.cc so the firmware source stays the single input.

Usage: trust_anchor_marker.py trust_anchors.cc [--key KEYFILE ...]
"""

import argparse
import hashlib
import re
import sys

DOMAIN = b"leaflab-trust-anchor-marker-v1\n"
HEX_LEN = 24


def marker(roots, keys=()):
    h = hashlib.sha256(DOMAIN)
    for tag, items in (("root", roots), ("key", keys)):
        for item in items:
            b = item.encode()
            h.update(b"%s:%d:" % (tag.encode(), len(b)) + b + b"\n")
    return h.hexdigest()[:HEX_LEN]


def roots_from_cc(text):
    """PEM strings from `constexpr char kName[] = "..." ...;` literals, in order."""
    roots = []
    for m in re.finditer(r"constexpr char k\w+\[\] =\s*((?:\s*\"[^\"\n]*\")+)\s*;", text):
        parts = re.findall(r'"([^"\n]*)"', m.group(1))
        roots.append("".join(p.replace("\\n", "\n") for p in parts))
    return roots


def keys_from_cc(text):
    """Non-empty provisioned signing-key PEMs from signing_keys.cc, in slot order."""
    return [k for k in roots_from_cc(text) if k]


def main():
    p = argparse.ArgumentParser()
    p.add_argument("trust_anchors_cc")
    p.add_argument("--key", action="append", default=[])
    a = p.parse_args()
    with open(a.trust_anchors_cc) as f:
        roots = roots_from_cc(f.read())
    keys = []
    for k in a.key:
        with open(k) as f:
            keys.append(f.read())
    if not roots:
        sys.exit("no roots found")
    print(marker(roots, keys))


if __name__ == "__main__":
    main()
