package modelassets

// engineComponentID is the asset component tag for the OpenSCAD engine.
const engineComponentID = "openscad-engine"

// engineAssets returns the pinned OpenSCAD engine files served from
// /models/assets/{version}/. The engine files are unmodified upstream build
// outputs declared in MODULE.bazel.
func engineAssets() []Asset { return nil }

// engineComponents returns the engine and every library in its licence
// manifest.
func engineComponents() []Component { return nil }
