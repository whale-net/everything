package modelassets

import (
	"embed"
	"encoding/json"
)

// engineComponentID is the asset component tag for the OpenSCAD engine.
const engineComponentID = "openscad-engine"

const contentTypeWasm = "application/wasm"

//go:embed openscad.js
var engineJS []byte

//go:embed openscad.wasm
var engineWasm []byte

//go:embed engine_libraries.json
var engineLibrariesJSON []byte

//go:embed all:engine_licences
var engineLicenceFiles embed.FS

// SourceLink is one upstream source reference for the engine.
type SourceLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type engineLibrary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Copyright   string `json:"copyright"`
	LicenceName string `json:"licence_name"`
}

type engineManifest struct {
	OpenSCADVersion string          `json:"openscad_version"`
	EngineSHA256    string          `json:"engine_sha256"`
	Notice          string          `json:"notice"`
	SourceLinks     []SourceLink    `json:"source_links"`
	Libraries       []engineLibrary `json:"libraries"`
}

func mustEngineManifest() engineManifest {
	var manifest engineManifest
	if err := json.Unmarshal(engineLibrariesJSON, &manifest); err != nil {
		panic("modelassets: invalid engine_libraries.json: " + err.Error())
	}
	return manifest
}

func engineLicenceText(id string) string {
	data, err := engineLicenceFiles.ReadFile("engine_licences/" + id + "/LICENSE.txt")
	if err != nil || len(data) == 0 {
		panic("modelassets: missing licence text for engine library " + id)
	}
	return string(data)
}

// engineAssets returns the pinned OpenSCAD engine files served from
// /models/assets/{version}/. The engine files are unmodified upstream build
// outputs declared in MODULE.bazel.
func engineAssets() []Asset {
	return []Asset{
		{Name: "openscad.js", ContentType: contentTypeJS, Component: engineComponentID, Data: engineJS},
		{Name: "openscad.wasm", ContentType: contentTypeWasm, Component: engineComponentID, Data: engineWasm},
	}
}

// engineComponents returns the engine and every library in its licence
// manifest.
func engineComponents() []Component {
	manifest := mustEngineManifest()
	components := []Component{
		{
			ID:          engineComponentID,
			Name:        manifest.Notice,
			Version:     manifest.OpenSCADVersion,
			Copyright:   "Distributed under GPL-3.0-or-later, with NO WARRANTY",
			LicenceName: "GPL-3.0-or-later, NO WARRANTY",
			LicenceText: engineLicenceText(engineComponentID),
			SHA256:      manifest.EngineSHA256,
			SourceLinks: manifest.SourceLinks,
		},
	}
	for _, library := range manifest.Libraries {
		components = append(components, Component{
			ID:          library.ID,
			Name:        library.Name,
			Version:     library.Version,
			Copyright:   library.Copyright,
			LicenceName: library.LicenceName,
			LicenceText: engineLicenceText(library.ID),
		})
	}
	return components
}

// EngineManifestVersion is the OPENSCAD_VERSION the checked-in library list was
// made for.
func EngineManifestVersion() string {
	return mustEngineManifest().OpenSCADVersion
}

// Libraries returns the listed upstream libraries (without the engine row).
func Libraries() []Component {
	return engineComponents()[1:]
}
