#!/usr/bin/env python3
"""CI signing wrapper implementing the FIRMWARE_SIGN_COMMAND contract.

  ci_sign.py UNSIGNED_IN SIGNED_OUT PROVENANCE_JSON_OUT

Env: SIGNING_KEY (PEM text), BUILD_NUMBER, HARDWARE_TARGET, CHANNEL (prod only),
KEY_SLOT (default 0). The key is written to a mode-600 temp file removed on
exit and is never printed. If a `build.provenance.json` sidecar sits next to
UNSIGNED_IN, its trust_anchor_marker is copied into the output provenance.
"""

import hashlib
import json
import os
import subprocess
import sys
import tempfile

SIG_LEN_OFFSET = 80
SIGN_IMAGE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "sign_image.py")
SIDECAR = "build.provenance.json"


def signature_digest(image):
    n = image[SIG_LEN_OFFSET]
    sig = image[SIG_LEN_OFFSET + 1:SIG_LEN_OFFSET + 1 + n]
    if not 0 < n <= 72 or len(sig) != n:
        raise ValueError("malformed signature in envelope")
    return hashlib.sha256(sig).hexdigest()


def main(argv, env):
    if len(argv) != 3:
        sys.exit("usage: ci_sign.py UNSIGNED_IN SIGNED_OUT PROVENANCE_JSON_OUT")
    src, dst, prov_out = argv
    key = env.get("SIGNING_KEY", "")
    if not key.strip():
        sys.exit("SIGNING_KEY is not set")
    if env.get("CHANNEL") != "prod":
        sys.exit("CHANNEL must be prod; refusing to sign")
    target = env.get("HARDWARE_TARGET", "")
    if not target:
        sys.exit("HARDWARE_TARGET is not set")
    try:
        build = int(env.get("BUILD_NUMBER", ""))
    except ValueError:
        sys.exit("BUILD_NUMBER must be a positive integer")
    slot = env.get("KEY_SLOT", "0") or "0"
    if not slot.isdigit():
        sys.exit("KEY_SLOT must be a non-negative integer")

    fd, key_path = tempfile.mkstemp(suffix=".pem")
    try:
        os.fchmod(fd, 0o600)
        with os.fdopen(fd, "w") as f:
            f.write(key if key.endswith("\n") else key + "\n")
        subprocess.run(
            [sys.executable, SIGN_IMAGE, "sign", "--key", key_path, "--target", target,
             "--channel", "prod", "--build", str(build), src, dst],
            check=True, stdout=subprocess.DEVNULL)
    finally:
        os.unlink(key_path)

    with open(dst, "rb") as f:
        prov = {"signature_digest": signature_digest(f.read()), "key_slot_id": slot}
    sidecar = os.path.join(os.path.dirname(os.path.abspath(src)), SIDECAR)
    if os.path.exists(sidecar):
        with open(sidecar) as f:
            marker = json.load(f).get("trust_anchor_marker")
        if marker:
            prov["trust_anchor_marker"] = marker
    with open(prov_out, "w") as f:
        json.dump(prov, f, indent=2, sort_keys=True)
        f.write("\n")


if __name__ == "__main__":
    main(sys.argv[1:], os.environ)
