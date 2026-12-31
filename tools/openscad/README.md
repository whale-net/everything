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


## Simulation checks

`scad_sim_test` in `//tools/openscad:sim.bzl` sweeps parameters and asserts
the scenario renders empty geometry at every sample. The scenario file is an
`intersection()` of the parts that must not collide; empty means the constraint
holds.

```starlark
load("//tools/openscad:sim.bzl", "scad_sim_test")

scad_sim_test(
    name = "hinge_sweep_test",
    srcs = ["hinge_sweep.scad"],
    deps = ["//demo/openscad/scad:hinge"],
    params = {
        "angle": ["0", "15", "30", "45", "60", "75", "90"],
    },
)
```

The scenario reads the swept variable as a normal top-level OpenSCAD variable;
`-D angle=<value>` overrides its default:

```openscad
angle = 0;
intersection() {
    hinge_base();
    hinge_arm(angle);
}
```

For a rotating part such as a gear, sweep the rotation through a full turn
(`//demo/openscad/sim:gear_sweep_test`). Add clearance between intended
non-colliding faces — coplanar touching faces can produce a non-empty
`intersection()` and fail the check.

Each parameter combination is rendered with its own OpenSCAD invocation, so
test failures identify the exact sampled pose. Supported on Linux x86_64
only, matching the pinned AppImage.
