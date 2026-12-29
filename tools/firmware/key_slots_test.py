"""Signing key slot generation and the guard on which key may sign a release."""

import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest

from tools.firmware import key_slots as ks
from tools.firmware import trust_anchor_marker as tam


def _rloc(path):
    return os.path.join(os.environ["TEST_SRCDIR"], os.environ.get("TEST_WORKSPACE", "_main"), path)


def _read(path):
    with open(path) as f:
        return f.read()


def _new_public_key(*genkey):
    """Public PEM of a throwaway key."""
    priv = subprocess.check_output(["openssl", *genkey], stderr=subprocess.DEVNULL)
    return subprocess.run(["openssl", "pkey", "-pubout"], input=priv, check=True,
                          capture_output=True).stdout.decode()


def _p256():
    return _new_public_key("ecparam", "-name", "prime256v1", "-genkey", "-noout")


class GenerateTest(unittest.TestCase):
    def setUp(self):
        self.k0 = _read(_rloc("firmware/network/keys/prod_slot_0.pem"))
        self.k1 = _read(_rloc("firmware/network/keys/prod_slot_1.pem"))
        self.dev = _read(_rloc("firmware/network/keys/dev.pem"))

    def test_built_source_holds_the_slot_files_in_order(self):
        built = _read(_rloc("firmware/network/signing_keys.cc"))
        self.assertEqual(tam.roots_from_cc(built), [self.k0, self.k1, self.dev])

    def test_new_key_in_the_spare_slot_changes_the_marker(self):
        roots = ["r"]
        before = tam.marker(roots, tam.keys_from_cc(ks.generate(self.k0, self.k1, self.dev)))
        after = tam.marker(roots, tam.keys_from_cc(ks.generate(self.k0, _p256(), self.dev)))
        self.assertNotEqual(before, after)

    def test_empty_production_slot_is_unprovisioned(self):
        text = ks.generate(self.k0, "", self.dev)
        self.assertIn('constexpr char kProdKey1[] = "";', text)
        self.assertEqual(tam.roots_from_cc(text), [self.k0, "", self.dev])

    def test_rejects_unusable_slots(self):
        rsa = _new_public_key("genrsa", "2048")
        p384 = _new_public_key("ecparam", "-name", "secp384r1", "-genkey", "-noout")
        private = "-----BEGIN EC PRIVATE KEY-----\nAAAA\n-----END EC PRIVATE KEY-----\n"
        for name, slots, want in (
                ("rsa", (self.k0, rsa), "P-256"),
                ("p384", (self.k0, p384), "P-256"),
                ("private key", (self.k0, private), "PUBLIC KEY"),
                ("two keys", (self.k0, self.k1 + self.k0), "exactly one"),
                ("same key twice", (self.k0, self.k0), "same key"),
                ("dev key", (self.k0, self.dev), "dev key"),
                ("nothing", ("", ""), "no production slot")):
            with self.subTest(name), self.assertRaisesRegex(ValueError, want):
                ks.generate(*slots, self.dev)


FAKE_CLI = """#!%s
import json, sys
cmd = sys.argv[2]
state = json.load(open(sys.argv[0] + ".json"))
if cmd == "list":
    if state.get("broken"):
        sys.exit("Error: connection refused")
    print("BUILD  VERSION  PROMOTED TO  NOTES")
    for b in state["commits"]:
        envs = "dev,prod" if int(b) == state["promoted"] else "-"
        print("%%-7s%%-9s%%-13s%%s" %% (b, "v0.0." + b, envs, ""))
else:
    build = sys.argv[sys.argv.index("--build-number") + 1]
    print(json.dumps({"firmware": {"gitCommit": state["commits"][build]}}))
"""


class CheckSignerTest(unittest.TestCase):
    def setUp(self):
        cwd = os.getcwd()
        self.addCleanup(os.chdir, cwd)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        os.chdir(tmp.name)
        self._git("init", "-q")
        os.makedirs("firmware/network/keys")
        self.cli = os.path.abspath("cli")
        with open(self.cli, "w") as f:
            f.write(FAKE_CLI % sys.executable)
        os.chmod(self.cli, 0o755)
        self.old, self.spare, self.new = _p256(), _p256(), _p256()

    def _git(self, *args):
        env = dict(os.environ, HOME=os.getcwd(), GIT_AUTHOR_NAME="t", GIT_AUTHOR_EMAIL="t@t",
                   GIT_COMMITTER_NAME="t", GIT_COMMITTER_EMAIL="t@t")
        return subprocess.check_output(["git", *args], text=True, env=env).strip()

    def _commit(self, k0, k1):
        for path, pem in zip(ks.SLOT_PATHS, (k0, k1)):
            with open(path, "w") as f:
                f.write(pem)
        self._git("add", "firmware")
        self._git("commit", "-qm", "c", "--allow-empty")
        return self._git("rev-parse", "HEAD")

    def _check(self, commit, slot, commits, promoted=None, **extra):
        with open(self.cli + ".json", "w") as f:
            json.dump(dict(commits=commits, promoted=promoted, **extra), f)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            ks.check_signer(self.cli, "leaflab/sensorboard", 10, commit, slot)
        return out.getvalue()

    def test_rotation_release_is_signed_by_the_current_key(self):
        running = self._commit(self.old, self.spare)
        rotation = self._commit(self.old, self.new)
        self.assertIn("trusts the slot 0 key", self._check(rotation, 0, {"3": running}, 3))

    def test_new_key_cannot_sign_the_rotation_release(self):
        running = self._commit(self.old, self.spare)
        rotation = self._commit(self.old, self.new)
        with self.assertRaisesRegex(RuntimeError, "would reject"):
            self._check(rotation, 1, {"3": running}, 3)

    def test_new_key_signs_once_the_rotation_release_is_published(self):
        rotation = self._commit(self.old, self.new)
        self.assertIn("trusts the slot 1 key", self._check(rotation, 1, {"4": rotation}, 4))

    def test_unpromoted_rotation_release_is_not_enough(self):
        running = self._commit(self.old, self.spare)
        rotation = self._commit(self.old, self.new)
        with self.assertRaisesRegex(RuntimeError, "build 3"):
            self._check(rotation, 1, {"3": running, "4": rotation}, 3)

    def test_release_from_before_slot_files(self):
        text = ks.generate(self.old, self.spare, _p256())
        os.rmdir("firmware/network/keys")
        with open(ks.LEGACY_PATH, "w") as f:
            f.write(text)
        self._git("add", "firmware")
        self._git("commit", "-qm", "legacy")
        legacy = self._git("rev-parse", "HEAD")
        os.unlink(ks.LEGACY_PATH)
        os.makedirs("firmware/network/keys")
        rotation = self._commit(self.old, self.new)
        self._check(rotation, 0, {"3": legacy}, 3)
        with self.assertRaisesRegex(RuntimeError, "would reject"):
            self._check(rotation, 1, {"3": legacy}, 3)

    def test_unprovisioned_slot_cannot_sign(self):
        commit = self._commit(self.old, "")
        with self.assertRaisesRegex(RuntimeError, "no key in production slot 1"):
            self._check(commit, 1, {})

    def test_first_release_passes(self):
        self.assertIn("no board to satisfy", self._check(self._commit(self.old, ""), 0, {}))

    def test_registry_failure_is_not_a_pass(self):
        commit = self._commit(self.old, self.spare)
        with self.assertRaisesRegex(RuntimeError, "connection refused"):
            self._check(commit, 0, {}, broken=True)


if __name__ == "__main__":
    unittest.main()
