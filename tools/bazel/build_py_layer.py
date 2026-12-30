"""Deterministic single-pass tar builder for Python OCI image layers.

Reads a tab-separated manifest of ``src_path\tdest_path`` entries (files or
TreeArtifact directories) plus optional ``--symlink link_path=target`` entries
and streams them directly into a reproducible tar archive with mtime=0.

When ``--precompile`` is passed, any ``.py`` file that does not already have a
corresponding ``.pyc`` in the layer is compiled in parallel with
``UNCHECKED_HASH`` invalidation so ``mtime=0`` never invalidates bytecode at
container startup.
"""

import argparse
from concurrent.futures import ProcessPoolExecutor
import importlib.util
import io
import os
import py_compile
import stat
import tarfile
import tempfile


def _pyc_dest_for(dest: str) -> str:
    return importlib.util.cache_from_source(dest)


def _compile_one(item: tuple[str, str, str]) -> tuple[str, bytes] | None:
    src, dest, tmpdir = item
    # Unique temp filename per task so parallel workers never collide.
    cfile = os.path.join(tmpdir, f"{abs(hash(dest))}_{os.getpid()}.pyc")
    try:
        py_compile.compile(
            src,
            cfile=cfile,
            dfile="/" + dest.lstrip("/"),
            doraise=True,
            invalidation_mode=py_compile.PycInvalidationMode.UNCHECKED_HASH,
        )
        with open(cfile, "rb") as f:
            data = f.read()
        return (_pyc_dest_for(dest), data)
    except (py_compile.PyCompileError, SyntaxError, ValueError, OSError):
        return None
    finally:
        if os.path.exists(cfile):
            os.unlink(cfile)


def _add_file(tf: tarfile.TarFile, src: str, dest: str, seen: set[str]) -> None:
    dest = dest.lstrip("/")
    if dest in seen:
        return
    seen.add(dest)

    st = os.stat(src)
    info = tarfile.TarInfo(name=dest)
    info.size = st.st_size
    info.mtime = 0
    info.uid = 0
    info.gid = 0
    info.uname = ""
    info.gname = ""
    info.mode = 0o755 if (st.st_mode & stat.S_IXUSR) else 0o644
    with open(src, "rb") as f:
        tf.addfile(info, f)


def _add_bytes(tf: tarfile.TarFile, dest: str, data: bytes, seen: set[str]) -> None:
    dest = dest.lstrip("/")
    if dest in seen:
        return
    seen.add(dest)

    info = tarfile.TarInfo(name=dest)
    info.size = len(data)
    info.mtime = 0
    info.uid = 0
    info.gid = 0
    info.uname = ""
    info.gname = ""
    info.mode = 0o644
    tf.addfile(info, io.BytesIO(data))


def _add_symlink(tf: tarfile.TarFile, link_path: str, target: str, seen: set[str]) -> None:
    link_path = link_path.lstrip("/")
    if link_path in seen:
        return
    seen.add(link_path)

    info = tarfile.TarInfo(name=link_path)
    info.type = tarfile.SYMTYPE
    info.linkname = target
    info.mtime = 0
    info.uid = 0
    info.gid = 0
    info.uname = ""
    info.gname = ""
    info.mode = 0o777
    tf.addfile(info)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--manifest", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--symlink", action="append", default=[])
    parser.add_argument("--precompile", action="store_true")
    args = parser.parse_args()

    entries: list[tuple[str, str]] = []
    with open(args.manifest, "r", encoding="utf-8") as mf:
        for raw_line in mf:
            line = raw_line.rstrip("\n")
            if not line:
                continue
            src, dest = line.split("\t", 1)
            if os.path.isdir(src):
                for root, dirs, files in os.walk(src, followlinks=True):
                    dirs.sort()
                    files.sort()
                    rel_root = os.path.relpath(root, src)
                    for fname in files:
                        fpath = os.path.join(root, fname)
                        rel_path = fname if rel_root == "." else os.path.join(rel_root, fname)
                        entries.append((fpath, os.path.join(dest, rel_path)))
            else:
                entries.append((src, dest))

    entries.sort(key=lambda item: item[1])

    compiled: list[tuple[str, bytes]] = []
    if args.precompile:
        existing_dests = {dest.lstrip("/") for _, dest in entries}
        to_compile = [
            (src, dest)
            for src, dest in entries
            if dest.endswith(".py")
            and _pyc_dest_for(dest.lstrip("/")) not in existing_dests
        ]
        if to_compile:
            with tempfile.TemporaryDirectory() as tmpdir:
                work = [(src, dest, tmpdir) for src, dest in to_compile]
                max_workers = min(os.cpu_count() or 4, len(work))
                if max_workers <= 1 or len(work) < 16:
                    results = [_compile_one(item) for item in work]
                else:
                    with ProcessPoolExecutor(max_workers=max_workers) as pool:
                        results = list(pool.map(_compile_one, work, chunksize=16))
                compiled = sorted(
                    (res for res in results if res is not None),
                    key=lambda item: item[0],
                )

    symlinks: list[tuple[str, str]] = []
    for spec in args.symlink:
        link_path, target = spec.split("=", 1)
        symlinks.append((link_path, target))
    symlinks.sort(key=lambda item: item[0])

    seen: set[str] = set()
    with tarfile.open(args.output, "w") as tf:
        for src, dest in entries:
            _add_file(tf, src, dest, seen)
        for dest, data in compiled:
            _add_bytes(tf, dest, data, seen)
        for link_path, target in symlinks:
            _add_symlink(tf, link_path, target, seen)


if __name__ == "__main__":
    main()
