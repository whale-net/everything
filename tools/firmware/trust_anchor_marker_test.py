"""The firmware's compiled-in marker equals the host tool's marker."""

import os
import subprocess
import unittest

from tools.firmware import trust_anchor_marker as tam


def _rloc(path):
    root = os.environ.get("RUNFILES_DIR") or os.path.join(
        os.environ["TEST_SRCDIR"], os.environ.get("TEST_WORKSPACE", "_main"))
    for base in (root, os.path.join(root, "_main")):
        p = os.path.join(base, path)
        if os.path.exists(p):
            return p
    raise FileNotFoundError(path)


class MarkerTest(unittest.TestCase):
    def _fw(self):
        out = subprocess.check_output(
            [_rloc("firmware/network/trust_anchor_marker_print")], text=True)
        return out.strip()

    def test_firmware_matches_host_tool(self):
        with open(_rloc("firmware/network/trust_anchors.cc")) as f:
            roots = tam.roots_from_cc(f.read())
        self.assertEqual(len(roots), 2)
        with open(_rloc("firmware/network/signing_keys.cc")) as f:
            keys = tam.keys_from_cc(f.read())
        self.assertEqual(len(keys), 1)  # dev key; prod slots unprovisioned
        self.assertEqual(self._fw(), tam.marker(roots, keys))
        self.assertEqual(len(self._fw()), tam.HEX_LEN)

    def test_changed_root_changes_marker(self):
        with open(_rloc("firmware/network/trust_anchors.cc")) as f:
            roots = tam.roots_from_cc(f.read())
        self.assertNotEqual(tam.marker(roots), tam.marker([roots[0] + "x", roots[1]]))
        self.assertNotEqual(tam.marker(roots), tam.marker(roots, ["key"]))


if __name__ == "__main__":
    unittest.main()
