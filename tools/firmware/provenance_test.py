"""Sidecar marker is deterministic and tracks CA / key-slot changes."""

import json
import os
import subprocess
import unittest

from tools.firmware import provenance as prov


def _rloc(path):
    root = os.environ.get("RUNFILES_DIR") or os.path.join(
        os.environ["TEST_SRCDIR"], os.environ.get("TEST_WORKSPACE", "_main"))
    for base in (root, os.path.join(root, "_main")):
        p = os.path.join(base, path)
        if os.path.exists(p):
            return p
    raise FileNotFoundError(path)


def _read(path):
    with open(_rloc(path)) as f:
        return f.read()


class ProvenanceTest(unittest.TestCase):
    def setUp(self):
        self.ca = _read("firmware/network/trust_anchors.cc")
        self.keys = _read("firmware/network/signing_keys.cc")

    def test_deterministic_and_fields(self):
        a = prov.build("esp32-elegoo", 7, self.ca, self.keys)
        b = prov.build("esp32-elegoo", 7, self.ca, self.keys)
        self.assertEqual(a, b)
        self.assertEqual(a["hardware_target"], "esp32-elegoo")
        self.assertEqual(a["build_number"], 7)
        self.assertEqual(len(a["trust_anchor_marker"]), prov.tam.HEX_LEN)
        self.assertEqual([s["id"] for s in a["key_slots"]], ["ProdKey0", "ProdKey1", "DevKey"])
        self.assertEqual([s["provisioned"] for s in a["key_slots"]], [True, True, True])

    def test_marker_changes_with_ca(self):
        base = prov.build("t", 1, self.ca, self.keys)["trust_anchor_marker"]
        changed = self.ca.replace("-----BEGIN CERTIFICATE-----", "-----BEGIN CERTIFICATE-----\\nAAAA", 1)
        self.assertNotEqual(changed, self.ca)
        self.assertNotEqual(base, prov.build("t", 1, changed, self.keys)["trust_anchor_marker"])

    def test_marker_changes_with_key_slot(self):
        base = prov.build("t", 1, self.ca, self.keys)["trust_anchor_marker"]
        changed = self.keys.replace("MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEwSkS", "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEZZZZ", 1)
        self.assertNotEqual(changed, self.keys)
        self.assertNotEqual(base, prov.build("t", 1, self.ca, changed)["trust_anchor_marker"])

    def test_built_sidecar_matches_generator(self):
        with open(_rloc("leaflab/sensorboard/sensorboard.provenance.json")) as f:
            doc = json.load(f)
        self.assertEqual(doc, prov.build("esp32-elegoo", 0, self.ca, self.keys))


if __name__ == "__main__":
    unittest.main()
