"""Repository rule that pins and extracts an OpenSCAD AppImage."""

_SUPPORTED_BUILD = """\
package(default_visibility = ["//visibility:public"])

filegroup(
    name = "openscad_bin",
    srcs = ["squashfs-root/usr/bin/openscad"],
)

filegroup(
    name = "openscad_runtime",
    srcs = glob(["squashfs-root/**"], allow_empty = False),
)
"""

# Keep unsupported platforms skipping cleanly instead of failing analysis, so
# `bazel build //...` still works on macOS/arm64 hosts.
_UNSUPPORTED_BUILD = """\
package(default_visibility = ["//visibility:public"])

filegroup(
    name = "openscad_bin",
    srcs = [],
    target_compatible_with = ["@platforms//:incompatible"],
)

filegroup(
    name = "openscad_runtime",
    srcs = [],
    target_compatible_with = ["@platforms//:incompatible"],
)
"""

def _openscad_repository_impl(ctx):
    if ctx.os.name == "linux" and ctx.os.arch in ["x86_64", "amd64"]:
        ctx.download(
            url = ctx.attr.url,
            sha256 = ctx.attr.sha256,
            output = "openscad.AppImage",
            executable = True,
        )
        result = ctx.execute(
            ["./openscad.AppImage", "--appimage-extract"],
            timeout = 120,
        )
        if result.return_code != 0:
            fail("OpenSCAD AppImage extraction failed: " + result.stderr)
        ctx.delete("openscad.AppImage")
        ctx.file("BUILD.bazel", _SUPPORTED_BUILD)
    else:
        ctx.file("BUILD.bazel", _UNSUPPORTED_BUILD)

openscad_repository = repository_rule(
    implementation = _openscad_repository_impl,
    attrs = {
        "sha256": attr.string(mandatory = True),
        "url": attr.string(mandatory = True),
    },
    doc = "Downloads a pinned OpenSCAD AppImage and extracts its AppDir tree.",
)
