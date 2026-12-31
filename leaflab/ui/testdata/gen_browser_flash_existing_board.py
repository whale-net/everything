#!/usr/bin/env python3
"""Regenerate browser_flash_existing_board_nvs.bin for browser_flash_secrets_test.go."""

import importlib.util
import os

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))

spec = importlib.util.spec_from_file_location(
    "provision", os.path.join(ROOT, "leaflab", "sensorboard", "provision.py")
)
prov = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prov)

ns = {1: "creds", 4: "identity"}
rec = {
    (1, "wifi_ssid"): prov._str_entries(1, "wifi_ssid", "OldNet"),
    (1, "wifi_pass"): prov._str_entries(1, "wifi_pass", "old-wifi-pass"),
    (4, "credential"): prov._str_entries(4, "credential", "device-credential-secret-4b2e8d"),
    (4, "ar_mark"): prov._str_entries(4, "ar_mark", "3"),
}
with open(os.path.join(HERE, "browser_flash_existing_board_nvs.bin"), "wb") as f:
    f.write(prov.build_nvs(ns, rec))
