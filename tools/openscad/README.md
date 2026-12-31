# OpenSCAD

Hermetic Bazel rules for rendering `.scad` models to STL.

The pinned OpenSCAD binary comes from the OpenSCAD 2026.11-RC1 Linux x86_64
AppImage, extracted by the `openscad_linux_x86_64` repository rule in
`MODULE.bazel`. Rendering actions invoke it via `ctx.actions.run` with explicit
inputs; nothing is read from `$PATH`. The AppImage is x86_64-only, so targets
are marked incompatible on other platforms.

## Usage

```starlark
load("//tools/openscad:openscad.bzl", "scad_library", "scad_object")

scad_library(
    name = "bracket",
    srcs = ["bracket.scad"],
)

scad_object(
    name = "cube",
    srcs = ["main.scad"],          # use <bracket.scad>
    out = "cube.stl",
    deps = [":bracket"],
)
```

Build the STL:

```bash
bazel build //demo/openscad:bracket
file bazel-bin/demo/openscad/bracket.stl
```

`srcs` on `scad_object` must contain exactly one main `.scad` file. Put
libraries in `scad_library` targets and list them in `deps`; OpenSCAD resolves
`use` / `include` paths relative to the main file, and Bazel preserves those
relative paths in the sandbox.
