#!/usr/bin/env python3
"""Emit the firmware provenance sidecar (JSON) for CI to read.

Usage: provenance.py --hardware-target T --build-number N \
         --trust-anchors trust_anchors.cc --signing-keys signing_keys.cc --out FILE
No signing happens here; the marker is an opaque hash of the CA/key slots.
"""

import argparse
import json
import re

from tools.firmware import trust_anchor_marker as tam


def key_slots(text):
    """[{id, provisioned}] for each kXxxKey slot, in source order."""
    return [
        {"id": m.group(1), "provisioned": bool(m.group(2).strip().strip('"\\n '))}
        for m in re.finditer(r"constexpr char k(\w+)\[\] =\s*((?:\s*\"[^\"\n]*\")+)\s*;", text)
    ]


def build(hardware_target, build_number, anchors_text, keys_text):
    roots = tam.roots_from_cc(anchors_text)
    keys = tam.keys_from_cc(keys_text)
    if not roots:
        raise ValueError("no roots found")
    return {
        "hardware_target": hardware_target,
        "build_number": build_number,
        "trust_anchor_marker": tam.marker(roots, keys),
        "key_slots": key_slots(keys_text),
    }


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--hardware-target", required=True)
    p.add_argument("--build-number", type=int, required=True)
    p.add_argument("--trust-anchors", required=True)
    p.add_argument("--signing-keys", required=True)
    p.add_argument("--out", required=True)
    a = p.parse_args()
    with open(a.trust_anchors) as f1, open(a.signing_keys) as f2:
        doc = build(a.hardware_target, a.build_number, f1.read(), f2.read())
    with open(a.out, "w") as f:
        json.dump(doc, f, indent=2, sort_keys=True)
        f.write("\n")


if __name__ == "__main__":
    main()
