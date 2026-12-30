"""Root slot generation and the both-slots-at-once rotation guard."""

import base64
import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest

from tools.firmware import root_slots as rs
from tools.firmware import trust_anchor_marker as tam


def _rloc(path):
    return os.path.join(os.environ["TEST_SRCDIR"], os.environ.get("TEST_WORKSPACE", "_main"), path)


def _read(path):
    with open(path) as f:
        return f.read()


def _slot(label, size=300):
    """A syntactically valid slot file; the body is not a real certificate."""
    body = base64.b64encode((label * size)[:size].encode()).decode()
    lines = "".join(body[i:i + 64] + "\n" for i in range(0, len(body), 64))
    return "Name: %s\n-----BEGIN CERTIFICATE-----\n%s-----END CERTIFICATE-----\n" % (label, lines)


class GenerateTest(unittest.TestCase):
    def setUp(self):
        self.a = _read(_rloc("firmware/network/roots/slot_a.pem"))
        self.b = _read(_rloc("firmware/network/roots/slot_b.pem"))

    def test_built_source_holds_the_slot_files_in_order(self):
        built = _read(_rloc("firmware/network/trust_anchors.cc"))
        self.assertEqual(tam.roots_from_cc(built), [rs.parse_slot(self.a)[1], rs.parse_slot(self.b)[1]])

    def test_changing_one_slot_changes_the_marker(self):
        before = tam.marker(tam.roots_from_cc(rs.generate(self.a, self.b)))
        after = tam.marker(tam.roots_from_cc(rs.generate(self.a, _slot("test"))))
        self.assertNotEqual(before, after)

    def test_rejects_same_root_twice(self):
        with self.assertRaisesRegex(ValueError, "same root"):
            rs.generate(self.a, self.a.replace("Name: ", "Name: copy of "))

    def test_rejects_roots_too_big_for_the_firmware_buffer(self):
        with self.assertRaisesRegex(ValueError, "buffer"):
            rs.generate(self.a, _slot("big", 1700))

    def test_rejects_a_bundle_in_one_slot(self):
        with self.assertRaises(ValueError):
            rs.parse_slot(_slot("x") + _slot("y").split("\n", 1)[1])


FAKE_CLI = """#!%s
import json, sys
cmd = sys.argv[2]
state = json.load(open(sys.argv[0] + ".json"))
if cmd == "list":
    if state.get("broken"):
        sys.exit("Error: connection refused")
    if state.get("listing") is not None:
        print(state["listing"])
        sys.exit()
    print("BUILD  VERSION  PROMOTED TO  NOTES")
    for b in state["commits"]:
        envs = "dev,prod" if int(b) == state["promoted"] else "-"
        print("%%-7s%%-9s%%-13s%%s" %% (b, "v0.0." + b, envs, "" if envs != "-" else "built, not promoted"))
elif cmd != "get":
    sys.exit("unknown command " + cmd)
else:
    build = sys.argv[sys.argv.index("--build-number") + 1]
    print(json.dumps({"firmware": {"gitCommit": state["commits"][build]}}))
"""


class RotationTest(unittest.TestCase):
    def setUp(self):
        cwd = os.getcwd()
        self.addCleanup(os.chdir, cwd)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        os.chdir(tmp.name)
        self._git("init", "-q")
        os.makedirs("firmware/network/roots")
        self.cli = os.path.abspath("cli")
        with open(self.cli, "w") as f:
            f.write(FAKE_CLI % sys.executable)
        os.chmod(self.cli, 0o755)

    def _git(self, *args):
        env = dict(os.environ, HOME=os.getcwd(), GIT_AUTHOR_NAME="t", GIT_AUTHOR_EMAIL="t@t",
                   GIT_COMMITTER_NAME="t", GIT_COMMITTER_EMAIL="t@t")
        return subprocess.check_output(["git", *args], text=True, env=env).strip()

    def _slots(self, a, b):
        for path, label in zip(rs.SLOT_PATHS, (a, b)):
            with open(path, "w") as f:
                f.write(_slot(label))

    def _commit(self):
        self._git("add", "firmware")
        self._git("commit", "-qm", "c", "--allow-empty")
        return self._git("rev-parse", "HEAD")

    def _published(self, a, b):
        self._slots(a, b)
        return self._commit()

    def _check(self, commits, promoted, build=10, commit=None, **extra):
        """Release the working tree (or `commit`) as `build` against `commits`."""
        commit = commit or self._commit()
        with open(self.cli + ".json", "w") as f:
            json.dump(dict(commits=commits, promoted=promoted, **extra), f)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rs.check_rotation(self.cli, "leaflab/sensorboard", build, commit)
        return out.getvalue()

    def test_one_slot_replaced_passes(self):
        c = self._published("x1", "yr")
        self._slots("x1", "new")
        self.assertIn("1 of 2 roots kept", self._check({"3": c}, 3))

    def test_swapped_slots_keep_both(self):
        c = self._published("x1", "yr")
        self._slots("yr", "x1")
        self.assertIn("2 of 2 roots kept", self._check({"3": c}, 3))

    def test_both_slots_replaced_fails(self):
        c = self._published("x1", "yr")
        self._slots("new1", "new2")
        with self.assertRaisesRegex(RuntimeError, "replaces both slots"):
            self._check({"3": c}, 3)

    def test_second_step_must_overlap_what_boards_run(self):
        # Boards run x1+yr; an unpromoted x1+t exists; z+t overlaps only the latter.
        running = self._published("x1", "yr")
        unpromoted = self._published("x1", "t")
        self._slots("z", "t")
        with self.assertRaisesRegex(RuntimeError, "build 3"):
            self._check({"3": running, "4": unpromoted}, 3)

    def test_previous_recorded_build_counts_without_a_promotion(self):
        c = self._published("x1", "yr")
        self._slots("new1", "new2")
        with self.assertRaisesRegex(RuntimeError, "build 3"):
            self._check({"3": c}, None)

    def test_later_builds_and_the_current_one_are_ignored(self):
        old = self._published("x1", "yr")
        new = self._published("new1", "new2")
        self._slots("x1", "yr")
        self._check({"3": old, "10": new, "11": new}, None)

    def test_release_from_before_slot_files(self):
        pem = rs.parse_slot(_slot("x1"))[1]
        with open(rs.LEGACY_PATH, "w") as f:
            f.write(rs._literal("kIsrgRootX1", pem))
        c = self._commit()
        os.unlink(rs.LEGACY_PATH)
        self._slots("x1", "new")
        self.assertIn("1 of 2 roots kept", self._check({"3": c}, 3))
        self._slots("new1", "new2")
        with self.assertRaisesRegex(RuntimeError, "replaces both slots"):
            self._check({"3": c}, 3)

    def test_checks_the_released_commit_not_the_checkout(self):
        published = self._published("x1", "yr")
        bad = self._published("new1", "new2")
        self._slots("x1", "yr")
        with self.assertRaisesRegex(RuntimeError, "replaces both slots"):
            self._check({"3": published}, 3, commit=bad)

    def test_commit_without_pinned_roots_is_refused(self):
        empty = self._commit()
        with self.assertRaisesRegex(RuntimeError, "pins no trusted roots"):
            self._check({}, None, commit=empty)

    def test_newer_promoted_build_counts_after_a_rollback_rerun(self):
        old = self._published("x1", "yr")
        newer = self._published("z", "w")
        self._slots("x1", "yr")
        with self.assertRaisesRegex(RuntimeError, "build 12"):
            self._check({"3": old, "12": newer}, 12)

    def test_unrecognised_list_output_fails(self):
        self._slots("x1", "yr")
        for listing in ("", "BUILD  VERSION  ENVIRONMENTS\n3  v  prod",
                        "BUILD  VERSION  PROMOTED TO  NOTES\ngarbage", '{"firmware": []}'):
            with self.subTest(listing=listing), self.assertRaisesRegex(RuntimeError, "unrecognised"):
                self._check({}, None, listing=listing)

    def test_first_release_passes(self):
        self._slots("x1", "yr")
        self.assertIn("nothing to overlap", self._check({}, None))

    def test_registry_failure_is_not_a_pass(self):
        self._slots("x1", "yr")
        with self.assertRaisesRegex(RuntimeError, "connection refused"):
            self._check({}, None, broken=True)


if __name__ == "__main__":
    unittest.main()
