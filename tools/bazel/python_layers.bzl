"""Direct runfiles-splitting OCI layer rules for Python binaries.

Splits a py_binary's runfiles into independent third-party (py_deps_layer) and
application (py_app_layer) tar layers directly from Bazel providers:

- py_deps_layer only declares third-party @pypi files as action inputs, so
  editing application code hits Bazel's action cache 100% for the deps layer.
- py_app_layer only declares _main app files and non-pypi/non-python runfiles
  as action inputs, wires bootstrap_impl=script's .venv/bin/python* symlinks
  directly to the shared /opt/python3.13/<arch> layer, and injects the runfiles
  interpreter symlink.
- Both rules precompile missing .pyc bytecode with UNCHECKED_HASH invalidation
  so tar mtime=0 does not invalidate bytecode at container startup.
"""

_PYPI_PREFIX = "../rules_pycross++lock_repos+pypi"
_PYTHON_PREFIX = "../rules_python++python+python_"


def _runfiles_dest(short_path, runfiles_root):
    if short_path.startswith("../"):
        return runfiles_root + "/" + short_path[3:]
    return runfiles_root + "/_main/" + short_path


def _is_venv_python_symlink(short_path):
    return ".venv/bin/python" in short_path


def _py_deps_layer_impl(ctx):
    runfiles_root = "app/" + ctx.attr.binary_path + ".runfiles"
    default_info = ctx.attr.binary[DefaultInfo]

    inputs = []
    manifest_lines = []
    for f in default_info.default_runfiles.files.to_list():
        if f.short_path.startswith(_PYPI_PREFIX):
            inputs.append(f)
            manifest_lines.append("{}\t{}".format(f.path, _runfiles_dest(f.short_path, runfiles_root)))

    manifest = ctx.actions.declare_file(ctx.label.name + ".manifest")
    ctx.actions.write(manifest, "\n".join(manifest_lines) + ("\n" if manifest_lines else ""))

    out = ctx.actions.declare_file(ctx.label.name + ".tar")
    ctx.actions.run(
        outputs = [out],
        inputs = depset(direct = [manifest] + inputs),
        executable = ctx.executable._builder,
        arguments = ["--manifest", manifest.path, "--output", out.path, "--precompile"],
        mnemonic = "PyDepsLayer",
        progress_message = "Building Python deps layer %{output}",
    )
    return [DefaultInfo(files = depset([out]))]


py_deps_layer = rule(
    implementation = _py_deps_layer_impl,
    attrs = {
        "binary": attr.label(mandatory = True),
        "binary_path": attr.string(mandatory = True),
        "_builder": attr.label(
            default = Label("//tools/bazel:build_py_layer"),
            executable = True,
            cfg = "exec",
        ),
    },
)


def _strip_package_prefix(short_path, pkg):
    if pkg and short_path.startswith(pkg + "/"):
        return short_path[len(pkg) + 1:]
    return short_path


def _py_app_layer_impl(ctx):
    runfiles_root = "app/" + ctx.attr.binary_path + ".runfiles"
    default_info = ctx.attr.binary[DefaultInfo]
    pkg = ctx.label.package

    inputs = []
    manifest_lines = []
    venv_python_links = []

    # Top-level binary outputs (wrapper script, repo_mapping, etc.)
    for f in default_info.files.to_list():
        inputs.append(f)
        rel = _strip_package_prefix(f.short_path, pkg)
        manifest_lines.append("{}\tapp/{}".format(f.path, rel))

    # Non-pypi, non-python runfiles (app code, local libs, protobuf, etc.)
    python_repo_dir = None
    for f in default_info.default_runfiles.files.to_list():
        if f.short_path.startswith(_PYPI_PREFIX):
            continue
        if f.short_path.startswith(_PYTHON_PREFIX):
            if python_repo_dir == None:
                # "../rules_python++python+python_3_13_<arch>/..." -> "rules_python++python+python_3_13_<arch>"
                python_repo_dir = f.short_path[3:].split("/")[0]
            continue
        if _is_venv_python_symlink(f.short_path):
            # bootstrap_impl=script creates a build-time relative symlink under
            # _<bin>.venv/bin/python* that does not resolve in execroot; emit it
            # as an explicit tar symlink to /opt/python<ver>/<arch>/bin/<name>.
            venv_python_links.append((_runfiles_dest(f.short_path, runfiles_root), f.basename))
            continue
        inputs.append(f)
        manifest_lines.append("{}\t{}".format(f.path, _runfiles_dest(f.short_path, runfiles_root)))

    for sym in default_info.default_runfiles.symlinks.to_list():
        if _is_venv_python_symlink(sym.path):
            venv_python_links.append(("{}/_main/{}".format(runfiles_root, sym.path), sym.path.split("/")[-1]))
            continue
        inputs.append(sym.target_file)
        manifest_lines.append("{}\t{}/_main/{}".format(sym.target_file.path, runfiles_root, sym.path))

    for sym in default_info.default_runfiles.root_symlinks.to_list():
        inputs.append(sym.target_file)
        manifest_lines.append("{}\t{}/{}".format(sym.target_file.path, runfiles_root, sym.path))

    if python_repo_dir == None:
        fail("Could not determine rules_python interpreter directory from runfiles of {}".format(ctx.attr.binary.label))

    ver_prefix = "python_" + ctx.attr.python_version.replace(".", "_") + "_"
    if ver_prefix not in python_repo_dir:
        fail("Unexpected Python repo directory '{}' (expected '{}')".format(python_repo_dir, ver_prefix))
    arch = python_repo_dir.split(ver_prefix, 1)[1]
    opt_python = "/opt/python{}/{}".format(ctx.attr.python_version, arch)

    symlink_args = [
        "--symlink",
        "{}/{}={}".format(runfiles_root, python_repo_dir, opt_python),
    ]
    for link_dest, basename in venv_python_links:
        symlink_args.extend([
            "--symlink",
            "{}={}/bin/{}".format(link_dest, opt_python, basename),
        ])

    manifest = ctx.actions.declare_file(ctx.label.name + ".manifest")
    ctx.actions.write(manifest, "\n".join(manifest_lines) + ("\n" if manifest_lines else ""))

    out = ctx.actions.declare_file(ctx.label.name + ".tar")
    ctx.actions.run(
        outputs = [out],
        inputs = depset(direct = [manifest] + inputs),
        executable = ctx.executable._builder,
        arguments = [
            "--manifest",
            manifest.path,
            "--output",
            out.path,
            "--precompile",
        ] + symlink_args,
        mnemonic = "PyAppLayer",
        progress_message = "Building Python app layer %{output}",
    )
    return [DefaultInfo(files = depset([out]))]


py_app_layer = rule(
    implementation = _py_app_layer_impl,
    attrs = {
        "binary": attr.label(mandatory = True),
        "binary_path": attr.string(mandatory = True),
        "python_version": attr.string(default = "3.13"),
        "_builder": attr.label(
            default = Label("//tools/bazel:build_py_layer"),
            executable = True,
            cfg = "exec",
        ),
    },
)
