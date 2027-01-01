"""Tests for make_manifest.py."""

import json
import tempfile
import unittest
from pathlib import Path

import make_manifest

LOCK_PATH = Path(__file__).with_name("versions.lock")


def _component(**overrides):
    base = {
        "name": "zlib",
        "version": "1.3.1",
        "licence": "Zlib",
        "copyright": "Copyright (C) 1995-2024 Jean-loup Gailly and Mark Adler",
        "licence_file": "licences/zlib-LICENSE.txt",
        "source_sha256": "a" * 64,
        "kind": "library",
        "archives": ["libz.a"],
    }
    base.update(overrides)
    return base


class _Fixture:
    """Engine output, licence and source directories for one test."""

    def __init__(self, root: Path):
        self.root = root
        self.engine_dir = root / "out"
        self.sources_dir = root / "sources"
        self.engine_dir.mkdir()
        self.sources_dir.mkdir()
        (self.engine_dir / "openscad.js").write_text("// engine\n")
        (self.engine_dir / "openscad.wasm").write_bytes(b"\0asm")
        (self.engine_dir / "licences").mkdir()
        (self.engine_dir / "licences" / "zlib-LICENSE.txt").write_text("zlib licence\n")
        self.source_archive = self.engine_dir / "openscad-source.tar.gz"
        self.source_archive.write_bytes(b"source archive")
        self.linked_source = self.sources_dir / "zlib-1.3.1.tar"
        self.linked_source.write_bytes(b"zlib source")
        self.link_map = root / "openscad.wasm.map"
        self.link_map.write_text("libz.a(member.o)\n")
        self.lock = {
            "openscad_version": "2026.11-RC1",
            "engine_files": ["openscad.js", "openscad.wasm"],
            "source_archive_url_template": "https://example.invalid/engine-{version}-{revision}/openscad-source.tar.gz",
            "components": [self.component()],
        }

    def component(self, **overrides):
        return _component(
            source_sha256=make_manifest.file_sha256(self.linked_source),
            source_file="zlib-1.3.1.tar",
            **overrides,
        )

    def errors(self, components=None, linked_archives=None):
        return make_manifest.check_components(
            linked_archives if linked_archives is not None else ["libz.a"],
            components if components is not None else self.lock["components"],
            engine_dir=self.engine_dir,
            sources_dir=self.sources_dir,
        )

    def run_main(self, extra_args=()):
        lock_path = self.root / "versions.lock"
        lock_path.write_text(json.dumps(self.lock))
        out_path = self.root / "engine-manifest.json"
        argv = [
            "--lock",
            str(lock_path),
            "--link-map",
            str(self.link_map),
            "--engine-dir",
            str(self.engine_dir),
            "--sources-dir",
            str(self.sources_dir),
            "--source-archive",
            str(self.source_archive),
            "--revision",
            "3",
            "--out",
            str(out_path),
        ]
        argv.extend(extra_args)
        status = make_manifest.main(argv)
        return status, out_path


class MakeManifestTest(unittest.TestCase):
    def test_lock_has_openscad_version(self):
        lock = make_manifest.load_lock(LOCK_PATH)
        self.assertTrue(lock["openscad_version"])

    def test_lock_components_have_manifest_fields(self):
        lock = make_manifest.load_lock(LOCK_PATH)
        for component in lock["components"]:
            for field in make_manifest.REQUIRED_COMPONENT_FIELDS:
                self.assertIsInstance(component.get(field), str, (component.get("name"), field))
                self.assertTrue(component[field].strip(), (component.get("name"), field))
            self.assertRegex(component["source_sha256"], make_manifest.SHA256_RE)

    def test_lock_source_files_exist_in_lock_sources(self):
        lock = make_manifest.load_lock(LOCK_PATH)
        source_files = {s["file"] for s in lock["sources"]}
        for component in lock["components"]:
            source_file = component.get("source_file")
            if source_file:
                self.assertIn(source_file, source_files, component["name"])

    def test_parse_link_map_extracts_unique_archives(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "openscad.wasm.map"
            path.write_text(
                "/build/libz.a(zlib.o)\n"
                "/build/libfoo.a(bar.o)\n"
                "/build/libz.a(deflate.o)\n"
            )
            self.assertEqual(
                make_manifest.parse_link_map(path),
                ["/build/libfoo.a", "/build/libz.a"],
            )


class CheckComponentsTest(unittest.TestCase):
    def test_valid_component_passes(self):
        with tempfile.TemporaryDirectory() as tmp:
            self.assertEqual(_Fixture(Path(tmp)).errors(), [])

    def test_unlisted_linked_archive_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            errors = fixture.errors(linked_archives=["libz.a", "libmystery.a"])
            self.assertTrue(
                any("no manifest component" in e and "libmystery.a" in e for e in errors),
                errors,
            )

    def test_archive_matching_multiple_components_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            components = fixture.lock["components"] + [fixture.component(name="other")]
            errors = fixture.errors(components=components)
            self.assertTrue(
                any("matches multiple components" in e and "libz.a" in e for e in errors),
                errors,
            )

    def test_missing_licence_text_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.engine_dir / "licences" / "zlib-LICENSE.txt").unlink()
            errors = fixture.errors()
            self.assertTrue(
                any("missing licence text" in e and "zlib-LICENSE.txt" in e for e in errors),
                errors,
            )

    def test_empty_licence_text_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.engine_dir / "licences" / "zlib-LICENSE.txt").write_text("")
            errors = fixture.errors()
            self.assertTrue(
                any("empty licence text" in e and "zlib-LICENSE.txt" in e for e in errors),
                errors,
            )

    def test_source_checksum_mismatch_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.sources_dir / "zlib-1.3.1.tar").write_bytes(b"tampered")
            errors = fixture.errors()
            self.assertTrue(
                any("checksum mismatch" in e and "zlib-1.3.1.tar" in e for e in errors),
                errors,
            )

    def test_missing_source_archive_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.sources_dir / "zlib-1.3.1.tar").unlink()
            errors = fixture.errors()
            self.assertTrue(
                any("missing source archive" in e and "zlib-1.3.1.tar" in e for e in errors),
                errors,
            )

    def test_missing_component_field_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            component = fixture.component(licence="")
            errors = fixture.errors(components=[component])
            self.assertTrue(
                any("missing required field licence" in e for e in errors), errors
            )

    def test_invalid_source_sha256_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            component = fixture.component()
            component["source_sha256"] = "not-a-digest"
            errors = fixture.errors(components=[component])
            self.assertTrue(
                any("source_sha256 is not a sha256 digest" in e for e in errors), errors
            )


class MainTest(unittest.TestCase):
    def test_main_writes_manifest(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            status, out_path = fixture.run_main()
            self.assertEqual(status, 0)
            manifest = json.loads(out_path.read_text())
            self.assertEqual(manifest["openscad_version"], "2026.11-RC1")
            self.assertEqual(
                [f["name"] for f in manifest["engine_files"]],
                ["openscad.js", "openscad.wasm"],
            )
            self.assertEqual(
                manifest["source_archive"]["url"],
                "https://example.invalid/engine-2026.11-RC1-3/openscad-source.tar.gz",
            )
            self.assertEqual(manifest["components"][0]["name"], "zlib")
            self.assertEqual(
                manifest["source_archive"]["sha256"],
                make_manifest.file_sha256(fixture.source_archive),
            )

    def test_main_fails_on_unlisted_linked_archive(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            fixture.link_map.write_text("libz.a(member.o)\nlibmystery.a(other.o)\n")
            status, out_path = fixture.run_main()
            self.assertEqual(status, 1)
            self.assertFalse(out_path.exists())

    def test_main_fails_on_missing_licence_text(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.engine_dir / "licences" / "zlib-LICENSE.txt").unlink()
            status, out_path = fixture.run_main()
            self.assertEqual(status, 1)
            self.assertFalse(out_path.exists())

    def test_main_fails_on_checksum_mismatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.sources_dir / "zlib-1.3.1.tar").write_bytes(b"tampered")
            status, out_path = fixture.run_main()
            self.assertEqual(status, 1)
            self.assertFalse(out_path.exists())

    def test_main_fails_on_missing_engine_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = _Fixture(Path(tmp))
            (fixture.engine_dir / "openscad.wasm").unlink()
            status, out_path = fixture.run_main()
            self.assertEqual(status, 1)
            self.assertFalse(out_path.exists())


if __name__ == "__main__":
    unittest.main()
