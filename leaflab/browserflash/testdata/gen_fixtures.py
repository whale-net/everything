#!/usr/bin/env python3
"""Regenerate the byte-compatibility golden fixtures for //leaflab/browserflash."""

import importlib.util
import os
import struct

TESTDATA = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(TESTDATA)))
SENSORBOARD = os.path.join(ROOT, "leaflab", "sensorboard")
OUT = TESTDATA


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(SENSORBOARD, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


prov = _load("provision", "provision.py")
ident = _load("identity_image", "identity_image.py")


def _blob_entries(ns, key, payload):
    k = key.encode().ljust(16, b"\0")
    n_data = (len(payload) + 31) // 32
    data = prov._pack_entry(ns, 0x42, 1 + n_data, k,
                            struct.pack("<HHI", len(payload), 0xFFFF, prov._crc32(payload)))
    raw = [payload.ljust(n_data * 32, b"\xff")[i * 32:(i + 1) * 32] for i in range(n_data)]
    data = data[:3] + bytes([0]) + data[4:]
    data = data[:4] + struct.pack("<I", prov._crc32(data[0:4] + data[8:32])) + data[8:]
    idx = prov._pack_entry(ns, 0x48, 1, k, struct.pack("<IBBH", len(payload), 1, 0, 0xFFFF))
    return [data] + raw, idx


def _write(name, data):
    with open(os.path.join(OUT, name), "wb") as f:
        f.write(data)


def main():
    basic = {
        "api_host": "dev.example",
        "dev_ota": "1",
        "enrol_code": "ABC123",
        "mqtt_host": "rmq.whalenet.dev",
        "mqtt_port": "40006",
        "mqtt_tls": "true",
        "wifi_pass": "a-very-long-wifi-passphrase-over-32-bytes-long",
        "wifi_ssid": "MySSID",
    }
    _write("provision_apply_changes_basic.bin",
           prov.apply_changes(b"\xff" * prov._PARTITION_SIZE, basic))

    spill = {f"k{i:03d}": "v" * 40 for i in range(90)}
    _write("provision_apply_changes_spill.bin",
           prov.apply_changes(b"\xff" * prov._PARTITION_SIZE, spill))

    _write("identity_golden.bin", ident.make_identity_image("ABCDE12345", 7))

    ns = {1: "creds", 2: "config", 3: "update"}
    blob, idx = _blob_entries(2, "device_cfg", b"S" * 70)
    rec = {
        (1, "wifi_ssid"): prov._str_entries(1, "wifi_ssid", "OldNet"),
        (1, "wifi_pass"): prov._str_entries(1, "wifi_pass", "secret"),
        (1, "api_host"): prov._str_entries(1, "api_host", "old.example"),
        (2, "device_cfg"): blob + [idx],
        (3, "dev_ota"): prov._str_entries(3, "dev_ota", "1"),
    }
    board = prov.build_nvs(ns, rec)
    _write("board_nvs.bin", board)
    pns, prec = prov.parse_nvs(board)
    _write("board_nvs_rebuilt.bin", prov.build_nvs(pns, prec))


if __name__ == "__main__":
    main()
