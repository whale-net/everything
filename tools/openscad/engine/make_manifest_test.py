"""Tests for make_manifest.py; behaviour coverage lands in the Testing lane."""

import unittest
from pathlib import Path

import make_manifest


class MakeManifestTest(unittest.TestCase):
    def test_lock_has_openscad_version(self):
        lock = make_manifest.load_lock(Path(__file__).with_name("versions.lock"))
        self.assertTrue(lock["openscad_version"])


if __name__ == "__main__":
    unittest.main()
