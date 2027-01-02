# OpenSCAD

Hermetic Bazel rules for rendering `.scad` models to STL.

OpenSCAD 2026.11-RC1 ships a self-contained WebAssembly node build; the rules
run it with a pinned Node runtime (`MODULE.bazel`), all through
`ctx.actions.run` with explicit inputs. Nothing is read from `$PATH`, and the
native AppImage is not used because it still links host GL libraries. Node
archives cover Linux/macOS x86_64 and arm64; other platforms are marked
incompatible.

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


## Packaging models for a consumer

`scad_object` exposes its rendered STL and its main plus transitive `.scad`
sources through a provider. `scad_package` copies those outputs from the same
targets into the consuming package, renaming each STL to `leaflab-<id>.stl`
and placing `.scad` sources under `scripts/` with paths relative to `root`
preserved so `include <../breakout_box/box_lib.scad>` resolves.

```starlark
load("//tools/openscad:openscad.bzl", "scad_package")

scad_package(
    name = "packaged",
    objects = [
        "//leaflab/enclosures/breakout_box:mux_box",
    ],
)
```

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
test failures identify the exact sampled pose. A scenario that uses an undefined
module, function or variable fails, because it would otherwise render empty and
pass.

### Unintended merges

`checks.scad` has helpers for scenarios that compare parts. Add
`//tools/openscad:checks` to `deps` and `use` it by relative path:

```openscad
use <../../../tools/openscad/checks.scad>

no_merge() { pot_wall(); rail(); drain(); }   // no two children may overlap
must_cover() { pot(); shelf_probe(); }        // first must contain second
```

Inside one part's `union()` overlaps are usually wanted, so name the features
that must stay distinct; nothing can infer them from the finished mesh.

### Mesh checks

`scad_mesh_test` renders a printable part and checks the result itself: the
number of separate solids (`solids`, default 1) and that its lowest point is
z = 0 (`on_bed`, default true). Too few solids means separate parts merged; too
many means a loose piece or a sealed void.

```starlark
load("//tools/openscad:sim.bzl", "scad_mesh_test")

scad_mesh_test(
    name = "bracket_mesh_test",
    src = "bracket.scad",
    params = {"width": ["20", "40"]},
    deps = [":bracket_lib"],
)
```

## Browser engine

The browser WebAssembly OpenSCAD engine is the unmodified upstream
`OpenSCAD-{OPENSCAD_VERSION}-WebAssembly-web.zip` build, pinned in
`MODULE.bazel` and served by LeafLab (`leaflab/ui/modelassets`). Its licence
notices, source links and library list live beside the assets.
