#!/usr/bin/env python3
"""Provision an ESP32 device by changing only the named NVS settings.

Reads the board's default NVS partition (0x9000), changes only the named
keys, and writes it back, so unnamed keys (pushed sensor config in "config",
dev-update mode in "update") are preserved. Never touches the identity
partition. Values survive firmware reflashes and are never baked into the binary.

Minimal flow — Wi-Fi credentials and an enrolment code are all a board needs:
    --wifi-ssid S / --wifi-pass P / --enrol-code C

--api-host and the broker keys (mqtt_host, mqtt_port, mqtt_tls) are optional
overrides. An omitted key falls back to the broker endpoint from /v1/token or
to the flashed build's compile-time default (prod: api_host
device.leaflab.whalenet.dev, broker rmq.whalenet.dev:40006 over TLS). This
tool cannot inspect a flashed binary's defaults, so it only reports the keys
it was given.

Other settings (namespace "creds" unless noted):
    --api-host H          optional device-api host override
    --dev-ota on|off      (namespace "update", key "dev_ota")
    --clear KEY           remove a key (wifi_ssid, wifi_pass, api_host,
                          enrol_code, dev_ota, or any other creds key)

Usage (via Bazel):
    bazel run //leaflab/sensorboard:provision -- /dev/ttyUSB0 \\
        --wifi-ssid MySSID --wifi-pass MyPass --enrol-code ABC123

Usage (direct):
    python3 provision.py --esptool /path/to/esptool_wrapper \\
        /dev/ttyUSB0 --wifi-ssid MySSID --wifi-pass MyPass --enrol-code ABC123

Any key=value pairs are accepted; the firmware reads specific keys by name
(wifi_ssid, wifi_pass, mqtt_host, mqtt_port, mqtt_tls) from NVS namespace "creds".
"""

import argparse
import struct
import subprocess
import sys
import tempfile
import os
from binascii import crc32 as _binascii_crc32


# ── NVS binary generator ─────────────────────────────────────────────────────
# Generates a single 4096-byte NVS page containing one namespace and any
# number of string key-value entries.
#
# NVS page layout (ESP-IDF v5 format):
#   [Header: 32 B][Bitmap: 32 B][Entries: 126 × 32 B]
#
# Entry layout:
#   [ns_idx:1][type:1][span:1][chunk:1][crc32:4][key:16][data:8]
#   CRC32 covers ns_idx+type+span+chunk (4 B) + key (16 B) + data (8 B) = 28 B.
#
# String entry (type 0x21 = NVS_TYPE_STR):
#   data field: [len:2][crc16:2][0xFF:4]
#   Followed by (span-1) raw data entries, each 32 bytes, padded with 0xFF.
#   CRC16 is CRC-16/CCITT of the null-terminated string bytes.

_PAGE_SIZE      = 4096
_ENTRY_SIZE     = 32
_MAX_ENTRIES    = 126
_PARTITION_SIZE = 0x5000  # 20 KB — 5 NVS pages


def _crc32(data: bytes) -> int:
    # Matches esp_rom_crc32_le(0xFFFFFFFF, data, len):
    # init=0xFFFFFFFF, poly=0xEDB88320, no final XOR.
    # Note: binascii.crc32(data) ^ 0xFFFFFFFF is NOT the same formula.
    return _binascii_crc32(data, 0xFFFFFFFF) & 0xFFFFFFFF



def _page_header(seq_no: int = 0) -> bytes:
    """32-byte page header. CRC32 covers bytes 4-27 (seq+version+reserved)."""
    state  = 0xFFFFFFFE  # active
    ver    = 0xFE        # ESP-IDF v5 NVS page version (0xFF = erased sentinel)
    pre_crc = struct.pack("<IB", seq_no, ver) + b"\xFF" * 19  # 24 bytes
    crc = _crc32(pre_crc)
    return struct.pack("<I", state) + pre_crc + struct.pack("<I", crc)


def _bitmap(n_written: int) -> bytes:
    """32-byte entry state bitmap. Written entry i → clear bit (2*i)."""
    bits = bytearray(b"\xFF" * 32)
    for i in range(n_written):
        byte_idx = (2 * i) // 8
        bit_idx  = (2 * i) % 8
        bits[byte_idx] &= ~(1 << bit_idx)
    return bytes(bits)


def _pack_entry(ns: int, typ: int, span: int, key16: bytes, data8: bytes) -> bytes:
    """Pack a 32-byte NVS entry. CRC covers meta (4 B) + key (16 B) + data (8 B)."""
    chunk = 0xFF
    crc = _crc32(bytes([ns, typ, span, chunk]) + key16 + data8)
    return bytes([ns, typ, span, chunk]) + struct.pack("<I", crc) + key16 + data8


_NVS_KEY_MAX = 15  # ESP-IDF NVS key length limit (excluding NUL terminator)


def _validate_key(key_str: str) -> None:
    if len(key_str.encode()) > _NVS_KEY_MAX:
        raise ValueError(
            f"NVS key '{key_str}' is {len(key_str.encode())} bytes; "
            f"maximum is {_NVS_KEY_MAX}."
        )


def _ns_entry(name: str, ns_idx: int) -> bytes:
    """Namespace declaration entry (type 0x01)."""
    _validate_key(name)
    key  = name.encode().ljust(16, b"\x00")
    data = bytes([ns_idx]) + b"\xFF" * 7
    return _pack_entry(0, 0x01, 1, key, data)


def _str_entries(ns: int, key_str: str, value: str) -> list:
    """Header entry + data entries for a NUL-terminated string (type 0x21).

    ESP-IDF v5 NVS STR data field layout (bytes 24-31 of the entry):
      [len:2][0xFFFF:2][crc32_of_blob:4]
    The CRC32 is computed over the raw blob (string + NUL) with
    esp_rom_crc32_le(0xFFFFFFFF, blob, len), i.e. _crc32(blob).
    Storing a CRC-16 at bytes 2-3 (old v4 format) causes the library to
    detect a CRC mismatch and erase the entry on boot.
    """
    _validate_key(key_str)
    key  = key_str.encode().ljust(16, b"\x00")
    blob = value.encode("utf-8") + b"\x00"          # NVS stores NUL-terminated
    n_data = (len(blob) + _ENTRY_SIZE - 1) // _ENTRY_SIZE
    span = 1 + n_data
    blob_crc32 = _crc32(blob)
    data = struct.pack("<HHI", len(blob), 0xFFFF, blob_crc32)
    header = _pack_entry(ns, 0x21, span, key, data)
    padded = blob.ljust(n_data * _ENTRY_SIZE, b"\xFF")
    chunks = [padded[i * _ENTRY_SIZE:(i + 1) * _ENTRY_SIZE] for i in range(n_data)]
    return [header] + chunks


def make_nvs_partition(namespace: str, fields: dict) -> bytes:
    """Generate a full 20 KB NVS partition image (5 pages).

    Page 0 holds the credentials; pages 1-4 are all-0xFF (erased).
    Writing the full partition ensures stale data from prior sessions is
    overwritten, which is necessary because the NVS library uses seq_no to
    pick the active page and will ignore our page if older pages survive.
    """
    entries = [_ns_entry(namespace, 1)]
    for k, v in fields.items():
        entries.extend(_str_entries(1, k, v))
    n = len(entries)
    if n > _MAX_ENTRIES:
        raise ValueError(f"Too many NVS entries: {n} (max {_MAX_ENTRIES})")
    header = _page_header(seq_no=0)
    bitmap = _bitmap(n)
    body   = b"".join(entries).ljust(_MAX_ENTRIES * _ENTRY_SIZE, b"\xFF")
    page0  = header + bitmap + body
    assert len(page0) == _PAGE_SIZE, f"Bad page size: {len(page0)}"
    # Remaining pages are erased (all 0xFF)
    partition = page0 + b"\xFF" * (_PARTITION_SIZE - _PAGE_SIZE)
    assert len(partition) == _PARTITION_SIZE
    return partition


# ── Read-modify-write of an existing NVS image ──────────────────────────────

_SETTING_NS = {"dev_ota": "update"}  # every other key lives in "creds"
_BLOB_DATA, _BLOB_IDX, _NS_TYPE = 0x42, 0x48, 0x01
_USABLE_PAGES = _PARTITION_SIZE // _PAGE_SIZE - 1  # NVS keeps one page free


def namespace_for(key: str) -> str:
    return _SETTING_NS.get(key, "creds")


def parse_nvs(image: bytes):
    """Return (namespaces {idx: name}, records {(ns_idx, key): [raw entries]}).

    Later pages and entries supersede earlier ones. Unreadable pages are skipped.
    """
    pages = []
    for off in range(0, len(image) - _PAGE_SIZE + 1, _PAGE_SIZE):
        pg = image[off:off + _PAGE_SIZE]
        if pg[8] != 0xFE or struct.unpack_from("<I", pg, 28)[0] != _crc32(pg[4:28]):
            continue
        pages.append((struct.unpack_from("<I", pg, 4)[0], pg))
    pages.sort(key=lambda x: x[0])

    namespaces, records = {}, {}
    blobs = {}  # (ns, key) -> {"idx": entry|None, "data": {chunk: [entries]}}
    for _, pg in pages:
        i = 0
        while i < _MAX_ENTRIES:
            state = (pg[32 + (2 * i) // 8] >> ((2 * i) % 8)) & 3
            if state != 2:
                i += 1
                continue
            o = 64 + i * _ENTRY_SIZE
            e = pg[o:o + _ENTRY_SIZE]
            ns, typ, span = e[0], e[1], e[2]
            if struct.unpack_from("<I", e, 4)[0] != _crc32(e[0:4] + e[8:32]) \
                    or span < 1 or i + span > _MAX_ENTRIES:
                i += 1
                continue
            unit = [pg[o + k * _ENTRY_SIZE:o + (k + 1) * _ENTRY_SIZE] for k in range(span)]
            key = e[8:24].rstrip(b"\x00").decode("ascii", errors="replace")
            if ns == 0 and typ == _NS_TYPE:
                namespaces[e[24]] = key
            elif typ == _BLOB_IDX:
                blobs.setdefault((ns, key), {"idx": None, "data": {}})["idx"] = e
            elif typ == _BLOB_DATA:
                blobs.setdefault((ns, key), {"idx": None, "data": {}})["data"][e[3]] = unit
            else:
                records[(ns, key)] = unit
            i += span
    for (ns, key), b in blobs.items():
        idx = b["idx"]
        if idx is None:
            continue
        count, start = idx[28], idx[29]
        chunks = [b["data"].get(start + n) for n in range(count)]
        if any(c is None for c in chunks):
            continue
        records[(ns, key)] = [idx] + [e for c in chunks for e in c]
    return namespaces, records


def _units(entries):
    """Split a flat entry list into (header + continuation) units."""
    out, i = [], 0
    while i < len(entries):
        span = entries[i][2]
        out.append(entries[i:i + span])
        i += span
    return out


def build_nvs(namespaces: dict, records: dict) -> bytes:
    """Lay namespaces + records out into a full partition image."""
    units = [[_ns_entry(n, idx)] for idx, n in sorted(namespaces.items())]
    for entries in records.values():
        units.extend(_units(entries))
    pages, cur = [], []
    used = 0
    for u in units:
        if used + len(u) > _MAX_ENTRIES:
            pages.append(cur)
            cur, used = [], 0
        cur.extend(u)
        used += len(u)
    pages.append(cur)
    if len(pages) > _USABLE_PAGES:
        raise ValueError("NVS content does not fit in the partition")
    out = b""
    for seq, ents in enumerate(pages):
        hdr = bytearray(_page_header(seq_no=seq))
        if seq < len(pages) - 1:
            hdr[0:4] = struct.pack("<I", 0xFFFFFFFC)  # FULL
        body = b"".join(ents).ljust(_MAX_ENTRIES * _ENTRY_SIZE, b"\xFF")
        out += bytes(hdr) + _bitmap(len(ents)) + body
    return out.ljust(_PARTITION_SIZE, b"\xFF")


def apply_changes(existing: bytes, changes: dict) -> bytes:
    """changes: {key: value or None}. Only the named keys are set or removed."""
    namespaces, records = parse_nvs(existing) if existing else ({}, {})
    by_name = {n: i for i, n in namespaces.items()}
    for key, value in changes.items():
        ns_name = namespace_for(key)
        if ns_name not in by_name:
            if value is None:
                continue
            by_name[ns_name] = max(namespaces, default=0) + 1
            namespaces[by_name[ns_name]] = ns_name
        idx = by_name[ns_name]
        records.pop((idx, key), None)
        if value is not None:
            records[(idx, key)] = _str_entries(idx, key, value)
    return build_nvs(namespaces, records)


def _esptool_cmd(esptool: str) -> list[str]:
    return [sys.executable, esptool] if esptool.endswith(".py") else [esptool]


def _read_nvs(esptool: str, port: str) -> bytes:
    with tempfile.NamedTemporaryFile(suffix=".bin", delete=False) as f:
        path = f.name
    try:
        subprocess.check_call(_esptool_cmd(esptool) + [
            "--port", port, "--chip", "esp32",
            "--baud", "921600", "--before", "default-reset", "--after", "no-reset",
            "read-flash", "0x9000", hex(_PARTITION_SIZE), path])
        with open(path, "rb") as f:
            return f.read()
    finally:
        os.unlink(path)


def changes_from_args(args, parser) -> dict:
    """Named settings only; anything not named is absent from the result."""
    ch = {}
    for attr, key in (("wifi_ssid", "wifi_ssid"), ("wifi_pass", "wifi_pass"),
                      ("api_host", "api_host"), ("enrol_code", "enrol_code")):
        if getattr(args, attr) is not None:
            ch[key] = getattr(args, attr)
    if args.dev_ota is not None:
        ch["dev_ota"] = "1" if args.dev_ota == "on" else "0"
    for f in args.fields:
        if "=" not in f:
            parser.error(f"Expected key=value, got: {f!r}")
        k, _, v = f.partition("=")
        if not k:
            parser.error(f"Empty key in: {f!r}")
        ch[k] = v
    for k in args.clear:
        if k in ch:
            parser.error(f"{k} is both set and cleared")
        ch[k] = None
    if not ch:
        parser.error("name at least one setting to change")
    return ch


# ── Flash helper ─────────────────────────────────────────────────────────────

def flash_nvs(esptool: str, port: str, nvs_bin: str) -> None:
    cmd = _esptool_cmd(esptool) + [
        "--port", port,
        "--chip", "esp32",
        "--baud", "921600",
        "--before", "default-reset",
        "--after", "hard-reset",
        "write-flash",
        "--flash-mode", "dio",
        "--flash-freq", "80m",
        "--flash-size", "4MB",
        "0x9000", nvs_bin,
    ]
    print("$ " + " ".join(cmd))
    subprocess.check_call(cmd)


# ── Main ─────────────────────────────────────────────────────────────────────

def main() -> None:
    p = argparse.ArgumentParser(description="Change only the named NVS settings on an ESP32")
    p.add_argument("port", help="Serial port, e.g. /dev/ttyUSB0")
    p.add_argument("fields", nargs="*", metavar="key=value",
                   help="optional creds key=value overrides (e.g. mqtt_host=10.0.0.2)")
    p.add_argument("--wifi-ssid", help="Wi-Fi network name (minimal flow)")
    p.add_argument("--wifi-pass", help="Wi-Fi passphrase (minimal flow)")
    p.add_argument("--api-host", help="optional device-api host override")
    p.add_argument("--enrol-code", help="one-time enrolment code (minimal flow)")
    p.add_argument("--dev-ota", choices=["on", "off"])
    p.add_argument("--clear", action="append", default=[], metavar="KEY")
    p.add_argument("--esptool", required=True, help="Path to esptool wrapper binary")
    args = p.parse_args()
    changes = changes_from_args(args, p)

    shown = ", ".join(f"{k}=<cleared>" if v is None else k for k, v in changes.items())
    print(f"Provisioning {args.port}: {shown}")

    page = apply_changes(_read_nvs(args.esptool, args.port), changes)

    with tempfile.NamedTemporaryFile(suffix=".bin", delete=False) as f:
        f.write(page)
        tmp_path = f.name

    try:
        flash_nvs(args.esptool, args.port, tmp_path)
        print(f"\nProvisioned. Flash firmware next:")
        print(f"  bazel run //leaflab/sensorboard:flash -- {args.port}")
    finally:
        os.unlink(tmp_path)


if __name__ == "__main__":
    main()
