"""ci_sign.py signs with a throwaway key and emits matching provenance."""

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import unittest

from tools.firmware import ci_sign

SIGN = os.path.join(os.path.dirname(ci_sign.__file__), "sign_image.py")


class CiSignTest(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()
        kp = os.path.join(self.d, "k.pem")
        subprocess.run([sys.executable, SIGN, "keygen", kp], check=True, stdout=subprocess.DEVNULL)
        with open(kp) as f:
            self.key = f.read()
        self.slot_dir = os.path.join(self.d, "keys")
        os.mkdir(self.slot_dir)
        pub = self.public_pem(kp)
        other = os.path.join(self.d, "other.pem")
        subprocess.run([sys.executable, SIGN, "keygen", other], check=True, stdout=subprocess.DEVNULL)
        self.other_pub = self.public_pem(other)
        self.write_slot(0, pub)
        self.write_slot(1, pub)
        self.src = os.path.join(self.d, "image.bin")
        with open(self.src, "wb") as f:
            f.write(b"payload" * 100)
        self.dst = os.path.join(self.d, "out.bin")
        self.prov = os.path.join(self.d, "p.json")
        self.write_sidecar("provenance.json", {})
        self.env = {"SIGNING_KEY": self.key, "BUILD_NUMBER": "42",
                    "HARDWARE_TARGET": "esp32-elegoo", "CHANNEL": "prod"}

    def write_sidecar(self, name, body):
        with open(os.path.join(self.d, name), "w") as f:
            json.dump(body, f)

    def public_pem(self, key_path):
        return subprocess.check_output(["openssl", "ec", "-in", key_path, "-pubout"],
                                       stderr=subprocess.DEVNULL, text=True)

    def write_slot(self, slot, pem):
        with open(os.path.join(self.slot_dir, "prod_slot_%d.pem" % slot), "w") as f:
            f.write(pem)

    def run_wrapper(self, **over):
        ci_sign.main([self.src, self.dst, self.prov], {**self.env, **over}, self.slot_dir)

    def test_signs_and_writes_provenance(self):
        self.write_sidecar("provenance.json", {"trust_anchor_marker": "abc"})
        self.run_wrapper()
        img = open(self.dst, "rb").read()
        self.assertEqual(img[:4], b"LOTA")
        self.assertEqual(img[5], 0)  # prod channel
        self.assertEqual(int.from_bytes(img[8:12], "little"), 42)
        self.assertEqual(img[160:], b"payload" * 100)
        n = img[80]
        want = hashlib.sha256(img[81:81 + n]).hexdigest()
        p = json.load(open(self.prov))
        self.assertEqual(p, {"signature_digest": want, "key_slot_id": "0",
                             "trust_anchor_marker": "abc"})

    def test_signature_verifies(self):
        self.run_wrapper(KEY_SLOT="1")
        img = open(self.dst, "rb").read()
        kp = os.path.join(self.d, "k.pem")
        pub = subprocess.check_output(["openssl", "ec", "-in", kp, "-pubout"], stderr=subprocess.DEVNULL)
        pubp, sigp, msgp = (os.path.join(self.d, n) for n in ("pub", "sig", "msg"))
        open(pubp, "wb").write(pub)
        open(sigp, "wb").write(img[81:81 + img[80]])
        open(msgp, "wb").write(img[:80])
        subprocess.run(["openssl", "dgst", "-sha256", "-verify", pubp, "-signature", sigp, msgp],
                       check=True, stdout=subprocess.DEVNULL)
        self.assertEqual(json.load(open(self.prov))["key_slot_id"], "1")
        self.assertNotIn("trust_anchor_marker", json.load(open(self.prov)))

    def test_refuses_a_key_that_is_not_the_selected_slots(self):
        self.write_slot(1, self.other_pub)
        for slot, pem in (("1", None), ("0", ""), ("0", self.other_pub)):
            if pem is not None:
                self.write_slot(0, pem)
            with self.subTest(slot=slot, pem=pem), self.assertRaises(SystemExit) as cm:
                self.run_wrapper(KEY_SLOT=slot)
            self.assertIn("does not match", str(cm.exception))
            self.assertFalse(os.path.exists(self.dst))

    def test_refuses_an_unknown_slot(self):
        for slot in ("2", "-1", "x"):
            with self.subTest(slot), self.assertRaises(SystemExit) as cm:
                self.run_wrapper(KEY_SLOT=slot)
            self.assertIn("KEY_SLOT must be 0 or 1", str(cm.exception))

    def test_default_slot_dir_is_the_committed_keys(self):
        # A throwaway key must never pass against the real public keys.
        with self.assertRaises(SystemExit) as cm:
            ci_sign.main([self.src, self.dst, self.prov], self.env)
        self.assertIn("does not match", str(cm.exception))

    def test_legacy_sidecar_name_accepted(self):
        os.unlink(os.path.join(self.d, "provenance.json"))
        self.write_sidecar("build.provenance.json", {"trust_anchor_marker": "old"})
        self.run_wrapper()
        self.assertEqual(json.load(open(self.prov))["trust_anchor_marker"], "old")

    def test_missing_sidecar_errors_clearly(self):
        os.unlink(os.path.join(self.d, "provenance.json"))
        with self.assertRaises(SystemExit) as cm:
            self.run_wrapper()
        self.assertIn("provenance sidecar not found", str(cm.exception))

    def test_refuses_dev_and_missing_key(self):
        with self.assertRaises(SystemExit):
            self.run_wrapper(CHANNEL="dev")
        with self.assertRaises(SystemExit):
            self.run_wrapper(SIGNING_KEY="")
        self.assertFalse(os.path.exists(self.dst))


if __name__ == "__main__":
    unittest.main()
