#!/usr/bin/env python3
"""Render the smart-pot preview scene to PNG without a native OpenSCAD.

Exports each preview part with the pinned OpenSCAD WASM build and rasterises
the STLs with a small stdlib painter's-algorithm renderer. Usage:

    python3 render_preview.py <node> <openscad.js> [out_dir]
"""
import math
import os
import struct
import subprocess
import sys
import tempfile
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))

PARTS = {
    "pot": (210, 180, 140),
    "box": (170, 190, 210),
    "mux": (40, 120, 70),
    "sensors": (50, 120, 170),
    "lid": (215, 215, 215),
    "liner": (140, 140, 140),
    "soilfill": (95, 70, 48),
    "probe": (210, 205, 190),
    "remote": (40, 120, 70),
    "cables": (28, 28, 32),
}


def parse_stl(path):
    with open(path, "rb") as f:
        head = f.read(6)
    tris = []
    if head[:5].lower() == b"solid":
        with open(path, "r", errors="ignore") as f:
            verts = []
            for line in f:
                line = line.strip()
                if line.startswith("vertex"):
                    p = line.split()
                    verts.append((float(p[1]), float(p[2]), float(p[3])))
            for i in range(0, len(verts), 3):
                tris.append((verts[i], verts[i + 1], verts[i + 2]))
    else:
        with open(path, "rb") as f:
            data = f.read()
        n = struct.unpack("<I", data[80:84])[0]
        off = 84
        for _ in range(n):
            v = struct.unpack("<12fH", data[off:off + 50])
            tris.append(((v[3], v[4], v[5]), (v[6], v[7], v[8]), (v[9], v[10], v[11])))
            off += 50
    return tris


def sub(a, b):
    return (a[0] - b[0], a[1] - b[1], a[2] - b[2])


def cross(a, b):
    return (a[1] * b[2] - a[2] * b[1],
            a[2] * b[0] - a[0] * b[2],
            a[0] * b[1] - a[1] * b[0])


def dot(a, b):
    return a[0] * b[0] + a[1] * b[1] + a[2] * b[2]


def norm(a):
    l = math.sqrt(dot(a, a)) or 1.0
    return (a[0] / l, a[1] / l, a[2] / l)


def write_png(path, w, h, rgb):
    raw = bytearray()
    for y in range(h):
        raw.append(0)
        row = rgb[y * w * 3:(y + 1) * w * 3]
        raw.extend(row)

    def chunk(tag, data):
        c = struct.pack(">I", len(data)) + tag + data
        return c + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)

    png = b"\x89PNG\r\n\x1a\n"
    png += chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
    png += chunk(b"IDAT", zlib.compress(bytes(raw), 6))
    png += chunk(b"IEND", b"")
    with open(path, "wb") as f:
        f.write(png)


def render(part_tris, out, az=35, el=25, size=(1100, 850), center=None, radius=None):
    w, h = size
    az_r, el_r = math.radians(az), math.radians(el)
    direction = (math.cos(el_r) * math.cos(az_r),
                 math.cos(el_r) * math.sin(az_r),
                 math.sin(el_r))
    right = norm(cross((0, 0, 1), direction))
    up = norm(cross(direction, right))

    pts = [p for tris, _ in part_tris for t in tris for p in t]
    if center is None:
        cx = (min(p[0] for p in pts) + max(p[0] for p in pts)) / 2
        cy = (min(p[1] for p in pts) + max(p[1] for p in pts)) / 2
        cz = (min(p[2] for p in pts) + max(p[2] for p in pts)) / 2
        center = (cx, cy, cz)
    if radius is None:
        radius = max(math.sqrt(dot(sub(p, center), sub(p, center))) for p in pts)
    scale = 0.92 * min(w, h) / (2 * radius)

    light = norm((direction[0] + 0.4, direction[1] - 0.3, direction[2] + 0.8))

    draw = []
    for tris, col in part_tris:
        for a, b, c in tris:
            n = cross(sub(b, a), sub(c, a))
            if not n[2] and not n[0] and not n[1]:
                continue
            if dot(n, direction) <= 0:
                continue
            nn = norm(n)
            shade = 0.35 + 0.65 * max(0.0, dot(nn, light))
            zavg = (dot(sub(a, center), direction)
                    + dot(sub(b, center), direction)
                    + dot(sub(c, center), direction)) / 3
            sp = []
            for p in (a, b, c):
                r = sub(p, center)
                sx = w / 2 + dot(r, right) * scale
                sy = h / 2 - dot(r, up) * scale
                sp.append((sx, sy))
            draw.append((zavg, sp, col, shade))

    draw.sort(key=lambda t: t[0])

    img = bytearray([245, 245, 245] * (w * h))

    def put(x, y, r, g, b):
        i = (y * w + x) * 3
        img[i] = r
        img[i + 1] = g
        img[i + 2] = b

    for _, (p0, p1, p2), col, shade in draw:
        x0, y0 = p0
        x1, y1 = p1
        x2, y2 = p2
        minx = max(0, int(min(x0, x1, x2)))
        maxx = min(w - 1, int(max(x0, x1, x2)) + 1)
        miny = max(0, int(min(y0, y1, y2)))
        maxy = min(h - 1, int(max(y0, y1, y2)) + 1)
        den = (y1 - y2) * (x0 - x2) + (x2 - x1) * (y0 - y2)
        if abs(den) < 1e-9:
            continue
        r = min(255, int(col[0] * shade))
        g = min(255, int(col[1] * shade))
        b = min(255, int(col[2] * shade))
        inv = 1.0 / den
        for py in range(miny, maxy + 1):
            yc = py + 0.5
            for px in range(minx, maxx + 1):
                xc = px + 0.5
                l1 = ((y1 - y2) * (xc - x2) + (x2 - x1) * (yc - y2)) * inv
                l2 = ((y2 - y0) * (xc - x2) + (x0 - x2) * (yc - y2)) * inv
                if l1 >= 0 and l2 >= 0 and (l1 + l2) <= 1:
                    put(px, py, r, g, b)

    write_png(out, w, h, img)
    print("wrote", out)


def main():
    node = sys.argv[1]
    openscad_js = sys.argv[2]
    out_dir = sys.argv[3] if len(sys.argv) > 3 else HERE
    work = tempfile.mkdtemp(prefix="smartpot-preview-")

    def export(name):
        out = os.path.join(work, name + ".stl")
        subprocess.run(
            [node, openscad_js, "--export-format=stl",
             "-D", 'preview_part="%s"' % name, "-o", out,
             os.path.join(HERE, "preview.scad")],
            check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        return out

    part_paths = {name: export(name) for name in PARTS}
    part_tris = {name: (parse_stl(path), PARTS[name]) for name, path in part_paths.items()}

    def scene(names):
        return [part_tris[n] for n in names]

    # Hero shot: everything except the liner and soil, which would hide the pot.
    render(scene(["pot", "box", "mux", "sensors", "lid", "probe", "remote", "cables"]),
           os.path.join(out_dir, "smart-pot-preview.png"), az=40, el=22)

    # Sensor box close-up with the lid lifted off to show the two boards.
    render(scene(["box", "sensors", "lid"]),
           os.path.join(out_dir, "smart-pot-sensor-box.png"), az=55, el=25,
           size=(1000, 780), center=(78, 0, 90), radius=38)

    # Mux bay ports close-up.
    render(scene(["pot", "mux"]),
           os.path.join(out_dir, "smart-pot-mux-bay.png"), az=-22, el=12,
           size=(1000, 780), center=(78, -10, 52), radius=42)

    # Pot shell views replacing the old native-OpenSCAD renders.
    render(scene(["pot"]), os.path.join(out_dir, "smart-pot.png"), az=40, el=22)
    render(scene(["pot"]), os.path.join(out_dir, "smart-pot-inside.png"),
           az=30, el=58, size=(1000, 800))
    render(scene(["pot"]), os.path.join(out_dir, "smart-pot-bottom.png"),
           az=30, el=-55, size=(1000, 800))


if __name__ == "__main__":
    main()
