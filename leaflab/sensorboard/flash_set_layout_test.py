"""Asserts the USB flash set offsets match the ESP32 flash target."""

import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))  # runfiles _main
FLASH_SET_PY = os.path.join(ROOT, "tools/firmware/esp32/flash_set.py")
IDENTITY_OFFSET = 0x3D0000
REQUIRED = ("bootloader", "partitions", "otadata", "app")
EXPECTED_OFFSETS = [0x1000, 0x8000, 0xE000, 0x10000]


def _wrapper_offsets():
    with open(os.path.join(HERE, "flash_wrapper.sh")) as f:
        text = f.read()
    offsets = [int(m, 16) for m in re.findall(r'--segment "(0x[0-9a-fA-F]+)=', text)]
    return offsets, text


def _run_flash_set(out_dir, parts):
    cmd = [sys.executable, FLASH_SET_PY, "--out-dir", out_dir,
           "--chip", "esp32", "--flash-size", "4MB"]
    for name, offset, path in parts:
        cmd += ["--part", f"{name}={offset:#x}={path}"]
    return subprocess.run(cmd, capture_output=True, text=True)


def _source_files(tmp):
    paths = {}
    for name in REQUIRED:
        p = os.path.join(tmp, name + ".src")
        with open(p, "wb") as f:
            f.write(("DATA-" + name).encode())
        paths[name] = p
    return paths


class FlashSetLayoutTest(unittest.TestCase):
    def test_flash_set_offsets_match_flash_target(self):
        offsets, text = _wrapper_offsets()
        self.assertEqual(offsets, EXPECTED_OFFSETS,
                         f"flash_wrapper.sh segments must match the flash layout, got {offsets}")
        self.assertNotIn(IDENTITY_OFFSET, offsets)
        self.assertIn(f"--protect {IDENTITY_OFFSET:#x}:0x20000".lower(), text.lower())

        with tempfile.TemporaryDirectory() as tmp:
            srcs = _source_files(tmp)
            parts = list(zip(REQUIRED, offsets, [srcs[n] for n in REQUIRED]))
            out_dir = os.path.join(tmp, "set")
            r = _run_flash_set(out_dir, parts)
            self.assertEqual(r.returncode, 0, r.stderr)
            with open(os.path.join(out_dir, "flash_set.json")) as f:
                manifest = json.load(f)

            self.assertEqual(manifest["chip"], "esp32")
            self.assertEqual(manifest["flash_size"], "4MB")
            by_name = {p["name"]: p for p in manifest["parts"]}
            self.assertEqual(set(by_name), set(REQUIRED))
            for name, offset in zip(REQUIRED, offsets):
                self.assertEqual(by_name[name]["offset"], offset, name)
                self.assertNotEqual(offset, IDENTITY_OFFSET, name)
                self.assertEqual(set(by_name[name]), {"name", "offset", "size", "sha256"}, name)
            for name in REQUIRED:
                with open(srcs[name], "rb") as f:
                    data = f.read()
                self.assertEqual(by_name[name]["size"], len(data), name)
                self.assertEqual(by_name[name]["sha256"], hashlib.sha256(data).hexdigest(), name)
                if name != "app":
                    with open(os.path.join(out_dir, name + ".bin"), "rb") as f:
                        self.assertEqual(f.read(), data, name)
            self.assertFalse(os.path.exists(os.path.join(out_dir, "app.bin")),
                             "app must not be duplicated into the flash set")

    def test_flash_set_rejects_identity_and_incomplete(self):
        offsets, _ = _wrapper_offsets()
        with tempfile.TemporaryDirectory() as tmp:
            srcs = _source_files(tmp)
            parts = list(zip(REQUIRED, offsets, [srcs[n] for n in REQUIRED]))
            identity = list(parts) + [("identity", IDENTITY_OFFSET, srcs["otadata"])]
            r = _run_flash_set(os.path.join(tmp, "identity"), identity)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("identity", r.stderr)

            r = _run_flash_set(os.path.join(tmp, "incomplete"), parts[:3])
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("incomplete", r.stderr)

            r = _run_flash_set(os.path.join(tmp, "duplicate"), list(parts) + [parts[0]])
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("duplicate", r.stderr)

            r = _run_flash_set(os.path.join(tmp, "unknown"), list(parts) + [
                ("extra", 0x2000, srcs["otadata"])])
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("unknown", r.stderr)

    def test_flash_set_rejects_missing_source(self):
        offsets, _ = _wrapper_offsets()
        with tempfile.TemporaryDirectory() as tmp:
            srcs = _source_files(tmp)
            parts = list(zip(REQUIRED, offsets, [srcs[n] for n in REQUIRED]))
            parts[0] = (parts[0][0], parts[0][1], os.path.join(tmp, "does_not_exist.bin"))
            r = _run_flash_set(os.path.join(tmp, "missing"), parts)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("does not exist", r.stderr)

if __name__ == "__main__":
    unittest.main()
