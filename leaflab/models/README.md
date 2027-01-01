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
