"""Flash-layout invariants: routine flash never addresses the identity partition."""

import csv
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))  # runfiles _main
IDENTITY = 0x3D0000


def _read(name):
    with open(os.path.join(HERE, name)) as f:
        return f.read()


def _partitions():
    path = os.path.join(ROOT, "tools/firmware/esp32/partitions_ota_4MB.csv")
    rows = {}
    with open(path) as f:
        for r in csv.reader(l for l in f if not l.startswith("#")):
            r = [c.strip() for c in r]
            if len(r) >= 5:
                rows[r[0]] = (r[1], r[2], int(r[3], 0), int(r[4], 0))
    return rows


class FlashLayoutTest(unittest.TestCase):
    def test_partition_table_offsets(self):
        p = _partitions()
        self.assertEqual(p["nvs"][2:], (0x9000, 0x5000))
        self.assertEqual(p["otadata"][2:], (0xE000, 0x2000))
        self.assertEqual(p["ota_0"][2:], (0x10000, 0x1E0000))
        self.assertEqual(p["ota_1"][2:], (0x1F0000, 0x1E0000))
        self.assertEqual(p["identity"][2:], (0x3D0000, 0x20000))
        self.assertEqual(p["coredump"][2:], (0x3F0000, 0x10000))
        self.assertNotIn("factory", [v[1] for v in p.values()])
        self.assertEqual(p["coredump"][2] + p["coredump"][3], 0x400000)

    def test_routine_flash_never_addresses_identity(self):
        script = _read("flash_wrapper.sh").lower()
        self.assertIn("--segment", script)
        for addr in ("0x3d0000", "x3d0000"):
            self.assertNotIn(f'--segment "{addr}', script)
        self.assertNotIn("--erase-all", script)
        self.assertNotIn("identity_bin", script)
        self.assertIn("--protect 0x3d0000:0x20000", script)
        for seg in ("0x1000", "0x8000", "0xe000", "0x10000"):
            self.assertIn(f'--segment "{seg}=', script)

    def test_reenrol_erases_and_writes_identity(self):
        script = _read("flash_reenrol_from_scratch_wrapper.sh").lower()
        self.assertIn("--erase-all", script)
        self.assertIn('--segment "0x3d0000=$identity_bin"', script)
        self.assertNotIn("--protect", script)

    def test_flash_py_refuses_identity_segment(self):
        flash_py = os.path.join(ROOT, "tools/firmware/flash/flash.py")
        with tempfile.NamedTemporaryFile() as seg, tempfile.NamedTemporaryFile() as tool:
            seg.write(b"x" * 16)
            seg.flush()
            r = subprocess.run(
                [sys.executable, flash_py, "--tool", "esptool", "--esptool", tool.name,
                 "--protect", "0x3D0000:0x20000", "--segment", f"0x3D0000={seg.name}"],
                capture_output=True, text=True)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("protected", r.stderr)

    def test_identity_image_shape(self):
        sys.path.insert(0, HERE)
        import identity_image
        img = identity_image.make_identity_image("ABCDE12345", 7)
        self.assertEqual(len(img), 0x20000)
        self.assertIn(b"ABCDE12345", img)
        self.assertNotIn(b"device_key", img)


if __name__ == "__main__":
    unittest.main()
