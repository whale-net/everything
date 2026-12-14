import os
import subprocess
import sys
import tempfile
import unittest

SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "check_image_size.py")
LIMIT = 0x1E0000


def _run(size):
    with tempfile.NamedTemporaryFile() as f:
        f.truncate(size)
        return subprocess.run([sys.executable, SCRIPT, f.name, hex(LIMIT)],
                              capture_output=True, text=True)


class CheckImageSizeTest(unittest.TestCase):
    def test_exact_fit_passes(self):
        self.assertEqual(_run(LIMIT).returncode, 0)

    def test_oversized_fails(self):
        r = _run(LIMIT + 1)
        self.assertEqual(r.returncode, 1)
        self.assertIn("OTA slot", r.stderr)


if __name__ == "__main__":
    unittest.main()
