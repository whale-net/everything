"""Hermetic OpenSCAD rules.

Rendering runs OpenSCAD's WebAssembly node build with the pinned Node runtime
from @node_*; explicit inputs only, nothing is read from $PATH.
"""

_ScadLibraryInfo = provider(
    doc = "Transitive .scad sources for a model.",
    fields = {
        "files": "depset of .scad files",
    },
)

def _scad_library_impl(ctx):
    files = depset(
        ctx.files.srcs,
        transitive = [dep[_ScadLibraryInfo].files for dep in ctx.attr.deps],
    )
    return [
        DefaultInfo(files = files),
        _ScadLibraryInfo(files = files),
    ]

scad_library = rule(
    implementation = _scad_library_impl,
    attrs = {
        "srcs": attr.label_list(
            allow_files = [".scad"],
            mandatory = True,
            allow_empty = False,
        ),
        "deps": attr.label_list(providers = [_ScadLibraryInfo]),
    },
    doc = "Wrap .scad library files for use by scad_object().",
)

def _scad_object_impl(ctx):
    if ctx.outputs.out:
        stl = ctx.outputs.out
    else:
        stl = ctx.actions.declare_file(ctx.label.name + ".stl")

    srcs = ctx.files.srcs
    if len(srcs) != 1:
        fail("scad_object requires exactly one main .scad file in srcs")
    dep_files = depset(
        transitive = [dep[_ScadLibraryInfo].files for dep in ctx.attr.deps],
    )

    args = ctx.actions.args()
    args.add(ctx.file._openscad_js)
    args.add("--export-format=stl")
    args.add("-o", stl)
    args.add(srcs[0])

    ctx.actions.run(
        executable = ctx.file._node_bin,
        arguments = [args],
        inputs = depset(srcs + [ctx.file._openscad_js], transitive = [dep_files]),
        outputs = [stl],
        mnemonic = "OpenSCAD",
        progress_message = "Rendering %{output}",
    )

    return [
        DefaultInfo(files = depset([stl])),
        _ScadObjectInfo(
            main = srcs[0],
            stl = stl,
            srcs = depset(srcs, transitive = [dep_files]),
        ),
    ]

scad_object = rule(
    implementation = _scad_object_impl,
    attrs = {
        "deps": attr.label_list(providers = [_ScadLibraryInfo]),
        "out": attr.output(
            doc = "Output STL file. Defaults to <name>.stl.",
        ),
        "srcs": attr.label_list(
            allow_files = [".scad"],
            mandatory = True,
            allow_empty = False,
            doc = "Exactly one main .scad file.",
        ),
        "_node_bin": attr.label(
            default = Label("//tools/openscad:node_bin"),
            allow_single_file = True,
            cfg = "exec",
        ),
        "_openscad_js": attr.label(
            default = Label("//tools/openscad:openscad_js"),
            allow_single_file = True,
            cfg = "exec",
        ),
    },
    doc = "Render a .scad file to STL with the pinned OpenSCAD binary.",
)

_ScadObjectInfo = provider(
    doc = "Rendered STL and the main plus transitive .scad sources for a model.",
    fields = {
        "main": "Main .scad source File.",
        "stl": "Rendered STL File.",
        "srcs": "Depset of the main .scad file and all transitive .scad sources.",
    },
)

def _scad_package_impl(ctx):
    root = ctx.attr.root
    outputs = []
    packaged_srcs = {}

    for obj in ctx.attr.objects:
        info = obj[_ScadObjectInfo]
        model_id = obj.label.name

        stl_out = ctx.actions.declare_file("leaflab-%s.stl" % model_id)
        ctx.actions.symlink(output = stl_out, target_file = info.stl)
        outputs.append(stl_out)

        for src in info.srcs.to_list():
            if not src.short_path.startswith(root):
                fail("scad_package source %s is not under root %s" % (src.short_path, root))
            rel = src.short_path[len(root):]
            previous = packaged_srcs.get(rel)
            if previous != None:
                if previous.path != src.path:
                    fail("conflicting .scad sources for %s: %s and %s" % (rel, previous.path, src.path))
                continue
            packaged_srcs[rel] = src
            dest = ctx.actions.declare_file("scripts/" + rel)
            ctx.actions.symlink(output = dest, target_file = src)
            outputs.append(dest)

    return [DefaultInfo(files = depset(outputs))]

scad_package = rule(
    implementation = _scad_package_impl,
    attrs = {
        "objects": attr.label_list(
            mandatory = True,
            allow_empty = False,
            providers = [_ScadObjectInfo],
            doc = "scad_object targets to package, each with its STL and .scad sources.",
        ),
        "root": attr.string(
            default = "leaflab/enclosures/",
            doc = "Workspace path prefix stripped to preserve relative .scad include paths.",
        ),
    },
    doc = "Copy each scad_object's STL and .scad sources into the consuming package.",
)
