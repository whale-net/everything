"""Host test: provisioning changes one setting and leaves the rest of NVS intact."""

import contextlib
import importlib.util
import io
import os
import struct
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("provision", os.path.join(HERE, "provision.py"))
prov = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prov)


def _blob_entries(ns, key, payload):
    """Single-chunk blob (BLOB_IDX + BLOB_DATA) as the firmware's Preferences writes it."""
    k = key.encode().ljust(16, b"\0")
    n_data = (len(payload) + 31) // 32
    data = prov._pack_entry(ns, 0x42, 1 + n_data, k,
                            struct.pack("<HHI", len(payload), 0xFFFF, prov._crc32(payload)))
    raw = [payload.ljust(n_data * 32, b"\xff")[i * 32:(i + 1) * 32] for i in range(n_data)]
    data = data[:3] + bytes([0]) + data[4:]  # chunk index 0
    data = data[:4] + struct.pack("<I", prov._crc32(data[0:4] + data[8:32])) + data[8:]
    idx = prov._pack_entry(ns, 0x48, 1, k, struct.pack("<IBBH", len(payload), 1, 0, 0xFFFF))
    return [data] + raw, idx


def _board_image():
    """creds + config(blob) + update(dev_ota=1)."""
    ns = {1: "creds", 2: "config", 3: "update"}
    blob, idx = _blob_entries(2, "device_cfg", b"S" * 70)
    rec = {
        (1, "wifi_ssid"): prov._str_entries(1, "wifi_ssid", "OldNet"),
        (1, "wifi_pass"): prov._str_entries(1, "wifi_pass", "secret"),
        (1, "api_host"): prov._str_entries(1, "api_host", "old.example"),
        (2, "device_cfg"): blob + [idx],
        (3, "dev_ota"): prov._str_entries(3, "dev_ota", "1"),
    }
    return prov.build_nvs(ns, rec)


def _state(image):
    ns, rec = prov.parse_nvs(image)
    return ns, {k: b"".join(v) for k, v in rec.items()}


class ProvisionTest(unittest.TestCase):
    def test_roundtrip_is_lossless(self):
        img = _board_image()
        self.assertEqual(_state(prov.apply_changes(img, {})), _state(img))

    def test_change_one_setting_preserves_rest(self):
        img = _board_image()
        before = _state(img)
        after = _state(prov.apply_changes(img, {"wifi_ssid": "NewNet"}))
        self.assertEqual(after[0], before[0])
        changed = {k for k in before[1] if before[1][k] != after[1].get(k)}
        self.assertEqual(changed, {(1, "wifi_ssid")})
        self.assertEqual(set(after[1]), set(before[1]))

    def test_dev_ota_untouched_unless_named(self):
        img = _board_image()
        for ch in ({"wifi_pass": "x"}, {"enrol_code": "ABC"}, {"api_host": None}):
            _, rec = _state(prov.apply_changes(img, ch))
            self.assertEqual(rec[(3, "dev_ota")], _state(img)[1][(3, "dev_ota")])
        _, rec = _state(prov.apply_changes(img, {"dev_ota": "0"}))
        self.assertNotEqual(rec[(3, "dev_ota")], _state(img)[1][(3, "dev_ota")])

    def test_clear_removes_only_that_key(self):
        img = _board_image()
        _, rec = _state(prov.apply_changes(img, {"api_host": None}))
        self.assertNotIn((1, "api_host"), rec)
        self.assertIn((1, "wifi_ssid"), rec)
        self.assertIn((2, "device_cfg"), rec)

    def test_set_on_blank_flash_creates_namespace(self):
        ns, rec = _state(prov.apply_changes(b"\xff" * prov._PARTITION_SIZE, {"enrol_code": "ZZ"}))
        self.assertEqual(list(ns.values()), ["creds"])
        self.assertEqual(len(rec), 1)

    def test_dev_ota_has_own_namespace(self):
        ns, rec = _state(prov.apply_changes(b"\xff" * prov._PARTITION_SIZE, {"dev_ota": "1"}))
        self.assertEqual(list(ns.values()), ["update"])

    def test_spills_across_pages(self):
        img = _board_image()
        big = {f"k{i:03d}": "v" * 40 for i in range(90)}
        out = prov.apply_changes(img, big)
        _, rec = _state(out)
        self.assertEqual(len(rec), 5 + 90)
        self.assertIn((2, "device_cfg"), rec)

    def test_never_addresses_identity(self):
        src = open(os.path.join(HERE, "provision.py")).read()
        self.assertNotIn("0x3D0000", src.upper().replace("0X3D0000", "0x3D0000"))


class ProvisionOptionalOverridesTest(unittest.TestCase):
    def _run_main(self, argv):
        seen = {}
        orig = (prov._read_nvs, prov.flash_nvs, prov.apply_changes)
        prov._read_nvs = lambda esptool, port: b"\xff" * prov._PARTITION_SIZE
        prov.flash_nvs = lambda *a, **k: None

        def record_changes(img, changes):
            seen.update(changes)
            return orig[2](img, changes)

        prov.apply_changes = record_changes
        old_argv = sys.argv
        try:
            sys.argv = ["provision.py"] + argv
            with contextlib.redirect_stdout(io.StringIO()):
                prov.main()
        finally:
            sys.argv = old_argv
            prov._read_nvs, prov.flash_nvs, prov.apply_changes = orig
        return seen

    def test_minimal_flow_needs_only_wifi_and_enrol_code(self):
        changes = self._run_main([
            "/dev/ttyUSB0", "--wifi-ssid", "MySSID", "--wifi-pass", "MyPass",
            "--enrol-code", "ABC123", "--esptool", "esptool",
        ])
        self.assertEqual(changes, {
            "wifi_ssid": "MySSID", "wifi_pass": "MyPass", "enrol_code": "ABC123",
        })

    def test_api_host_and_broker_keys_are_optional_overrides(self):
        changes = self._run_main([
            "/dev/ttyUSB0", "--wifi-ssid", "MySSID", "--wifi-pass", "MyPass",
            "--enrol-code", "ABC123", "--api-host", "dev.example",
            "mqtt_host=h", "mqtt_port=1883", "mqtt_tls=true",
            "--esptool", "esptool",
        ])
        self.assertEqual(changes["api_host"], "dev.example")
        self.assertEqual(changes["mqtt_host"], "h")
        self.assertEqual(changes["mqtt_port"], "1883")
        self.assertEqual(changes["mqtt_tls"], "true")

    def test_help_marks_api_host_and_broker_overrides_optional(self):
        out = io.StringIO()
        old_argv = sys.argv
        try:
            sys.argv = ["provision.py", "--help"]
            with contextlib.redirect_stdout(out), self.assertRaises(SystemExit):
                prov.main()
        finally:
            sys.argv = old_argv
        help_text = out.getvalue()
        self.assertIn("optional device-api host override", help_text)
        self.assertIn("optional creds key=value overrides", help_text)
        self.assertIn("minimal flow", help_text)

    def test_docs_show_minimal_flow_and_build_defaults_fallback(self):
        for name in ("README.md", "CLAUDE.md"):
            with open(os.path.join(HERE, name), encoding="utf-8") as f:
                text = f.read()
            self.assertIn("--wifi-ssid", text, name)
            self.assertIn("--enrol-code", text, name)
            self.assertIn("optional", text.lower(), name)
            self.assertIn("compile-time defaults", text, name)
            self.assertIn("M7b", text, name)


if __name__ == "__main__":
    unittest.main()
