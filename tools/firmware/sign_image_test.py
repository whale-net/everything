"""Envelope layout and signature checks for sign_image.py."""

import hashlib
import os
import struct
import subprocess
import tempfile
import unittest

from tools.firmware import sign_image as si


class SignImageTest(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()
        self.key = os.path.join(self.d, "k.pem")
        subprocess.check_call(["openssl", "ecparam", "-name", "prime256v1",
                               "-genkey", "-noout", "-out", self.key])
        self.pub = os.path.join(self.d, "pub.pem")
        subprocess.check_call(["openssl", "ec", "-in", self.key, "-pubout",
                               "-out", self.pub], stderr=subprocess.DEVNULL)
        self.payload = b"firmware-bytes" * 50

    def _verify(self, img, pub=None):
        signed = img[:si.SIGNED_LEN]
        n = img[80]
        sig = img[81:81 + n]
        m, s = (os.path.join(self.d, x) for x in ("m", "s"))
        open(m, "wb").write(signed)
        open(s, "wb").write(sig)
        r = subprocess.run(["openssl", "dgst", "-sha256", "-verify",
                            pub or self.pub, "-signature", s, m],
                           capture_output=True)
        return r.returncode == 0

    def test_layout(self):
        img = si.make_image(self.payload, self.key, "esp32-elegoo", "dev", 42)
        self.assertEqual(img[:4], b"LOTA")
        self.assertEqual(img[4], 1)
        self.assertEqual(img[5], 1)
        self.assertEqual(struct.unpack("<II", img[8:16]), (42, len(self.payload)))
        self.assertEqual(img[16:48], hashlib.sha256(self.payload).digest())
        self.assertEqual(img[48:80].rstrip(b"\0"), b"esp32-elegoo")
        self.assertEqual(img[si.HEADER_SIZE:], self.payload)
        self.assertLessEqual(img[80], si.MAX_SIG)

    def test_signature_verifies_and_covers_header(self):
        img = si.make_image(self.payload, self.key, "t", "prod", 7)
        self.assertTrue(self._verify(img))
        bad = bytearray(img)
        bad[8] ^= 1  # tamper with build number
        self.assertFalse(self._verify(bytes(bad)))

    def test_other_key_does_not_verify(self):
        other = os.path.join(self.d, "o.pem")
        subprocess.check_call(["openssl", "ecparam", "-name", "prime256v1",
                               "-genkey", "-noout", "-out", other])
        opub = os.path.join(self.d, "opub.pem")
        subprocess.check_call(["openssl", "ec", "-in", other, "-pubout", "-out", opub],
                              stderr=subprocess.DEVNULL)
        img = si.make_image(self.payload, self.key, "t", "prod", 7)
        self.assertFalse(self._verify(img, opub))

    def test_rejects_bad_inputs(self):
        with self.assertRaises(ValueError):
            si.make_image(b"x", self.key, "t" * 40, "prod", 1)
        with self.assertRaises(ValueError):
            si.make_image(b"x", self.key, "t", "prod", 0)


if __name__ == "__main__":
    unittest.main()
