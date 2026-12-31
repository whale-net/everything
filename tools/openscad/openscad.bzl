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

    return [DefaultInfo(files = depset([stl]))]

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
