#!/usr/bin/env python3
"""Sign a firmware image into the OTA envelope (see firmware/ota/envelope.h).

  sign_image.py keygen KEY.pem          # new ECDSA P-256 key; prints public PEM
  sign_image.py sign --key KEY.pem --target T --channel dev|prod --build N \
      IN.bin OUT.ota

The dev private key lives on the operator workstation, never in the repo.
Requires the `openssl` CLI.
"""

import argparse
import hashlib
import os
import struct
import subprocess
import sys
import tempfile

HEADER_SIZE = 160
SIGNED_LEN = 80
MAX_SIG = 72
TARGET_LEN = 32
CHANNELS = {"prod": 0, "dev": 1}


def build_signed_part(payload, target, channel, build):
    tb = target.encode()
    if len(tb) >= TARGET_LEN:
        raise ValueError("hardware target too long")
    if not 0 < build < 2**32:
        raise ValueError("build must fit u32 and be > 0")
    head = b"LOTA" + bytes([1, CHANNELS[channel], 0, 0])
    head += struct.pack("<II", build, len(payload))
    head += hashlib.sha256(payload).digest()
    head += tb.ljust(TARGET_LEN, b"\0")
    assert len(head) == SIGNED_LEN
    return head


def openssl_sign(key_path, msg):
    with tempfile.TemporaryDirectory() as d:
        m = os.path.join(d, "m")
        with open(m, "wb") as f:
            f.write(msg)
        return subprocess.check_output(
            ["openssl", "dgst", "-sha256", "-sign", key_path, m])


def make_image(payload, key_path, target, channel, build):
    signed = build_signed_part(payload, target, channel, build)
    sig = openssl_sign(key_path, signed)
    if len(sig) > MAX_SIG:
        raise ValueError("signature too long")
    hdr = signed + bytes([len(sig)]) + sig
    return hdr.ljust(HEADER_SIZE, b"\0") + payload


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(dest="cmd", required=True)
    k = sub.add_parser("keygen")
    k.add_argument("key")
    s = sub.add_parser("sign")
    s.add_argument("--key", required=True)
    s.add_argument("--target", required=True)
    s.add_argument("--channel", choices=list(CHANNELS), required=True)
    s.add_argument("--build", type=int, required=True)
    s.add_argument("inp")
    s.add_argument("out")
    a = p.parse_args()
    if a.cmd == "keygen":
        if os.path.exists(a.key):
            sys.exit(f"{a.key} exists; refusing to overwrite")
        subprocess.check_call(["openssl", "ecparam", "-name", "prime256v1",
                               "-genkey", "-noout", "-out", a.key])
        os.chmod(a.key, 0o600)
        sys.stdout.write(subprocess.check_output(
            ["openssl", "ec", "-in", a.key, "-pubout"],
            stderr=subprocess.DEVNULL, text=True))
        return
    with open(a.inp, "rb") as f:
        payload = f.read()
    with open(a.out, "wb") as f:
        f.write(make_image(payload, a.key, a.target, a.channel, a.build))


if __name__ == "__main__":
    main()
