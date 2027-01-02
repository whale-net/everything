# LeafLab models

`leaflab/models` packages the printable LeafLab enclosure catalogue: metadata,
the `.scad` sources with their local library dependencies, and the default
STLs rendered by Bazel.

The package is built from `//leaflab/enclosures` targets via
`scad_package` in `//tools/openscad:openscad.bzl`.

```sh
bazel build //leaflab/models
bazel test //leaflab/models/... //leaflab/enclosures/...
```

## Adding a parameter

Each model's customizable dimensions live in `Model.Parameters` (JSON shape
defined by `Parameter` in `params.go`).

1. Declare the variable in the `.scad` file that owns it, or in the shared
   library both mating parts include, with its default and an OpenSCAD
   customizer range on the same line: `mux_board_l = 31.5; // [24:0.1:40]`.
2. Add a `Parameter` in `params.go` with the same `Name`, default and bounds,
   a plain-words `Label` and `Measure` saying where to put the calipers, unit
   `mm`, and no mates.
3. Attach it to every model that offers it in `catalog.go` using
   `withMates(...)`, naming the other models in its mating group. Mating parts
   must share the same name, label, default, bounds and step, and mates are
   symmetric across the group. Parameters that affect no other part pass no
   mates.
4. List the model's parameters and mates in `params_test.go`, and add the
   model and its parameter names to the table in `param_render_test.mjs`.

## Model families

Each `Model` belongs to a non-empty `Family`; `Enclosure.Families()` groups an
enclosure's models by family in first-appearance order so `/models` and the
detail page's sibling list keep like parts together. Add a new part to an
existing family name where one fits, and keep families non-empty.

The Go tests check that the parameter list, ranges and mates match the
packaged scripts. The render test runs the pinned OpenSCAD engine over the
packaged scripts (sharded across four runs) and proves that each parameter
alone, all-min and all-max change the STL geometry. Models with fixed sizes
state them in `FixedNote`; models with no adjustable sizes set
`NoParametersNote`.

