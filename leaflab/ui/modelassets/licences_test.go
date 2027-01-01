package modelassets

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func componentsByID(t *testing.T) map[string]Component {
	t.Helper()
	out := map[string]Component{}
	for _, component := range Components() {
		_, exists := out[component.ID]
		require.False(t, exists, "duplicate component id %q", component.ID)
		out[component.ID] = component
	}
	return out
}

func TestComponentsMatchRegistryComponents(t *testing.T) {
	fromAssets := map[string]bool{}
	for _, asset := range All() {
		if asset.Component != "" {
			fromAssets[asset.Component] = true
		}
	}
	fromManifest := map[string]bool{}
	for _, component := range Components() {
		fromManifest[component.ID] = true
	}
	for id := range fromAssets {
		assert.True(t, fromManifest[id], "asset component tag %q missing from manifest", id)
	}
	assert.True(t, fromManifest[engineComponentID], "manifest missing engine component")
}

func TestEngineLibraryListMatchesPinAndLicences(t *testing.T) {
	manifest := mustEngineManifest()
	if manifest.OpenSCADVersion != openscadVersionPinned {
		t.Fatalf("engine_libraries.json openscad_version %q does not match OPENSCAD_VERSION %q; update the pin sha256 and the list", manifest.OpenSCADVersion, openscadVersionPinned)
	}
	for _, library := range manifest.Libraries {
		if strings.TrimSpace(engineLicenceText(library.ID)) == "" {
			t.Errorf("engine library %q has no licence text; update the pin sha256 and the list", library.ID)
		}
	}
}

func TestEngineNoticeNamesLicenceAndSources(t *testing.T) {
	byID := componentsByID(t)
	engine, ok := byID[engineComponentID]
	require.True(t, ok, "manifest missing engine")
	assert.Contains(t, engine.Name, "OpenSCAD, unmodified upstream build")
	assert.Contains(t, engine.LicenceText, "NO WARRANTY")
	assert.Contains(t, engine.LicenceText, "GNU GENERAL PUBLIC LICENSE")
	require.NotEmpty(t, engine.SourceLinks)
	assert.NotEmpty(t, engine.SHA256)
	openscad, ok := byID["openscad"]
	require.True(t, ok, "manifest missing openscad")
	assert.Contains(t, openscad.LicenceText, "CGAL")
	assert.Contains(t, openscad.LicenceText, "GNU GENERAL PUBLIC LICENSE")
}

func TestComponentsFieldsNonEmpty(t *testing.T) {
	require.NotEmpty(t, Components())
	for _, component := range Components() {
		assert.NotEmpty(t, component.ID)
		assert.NotEmpty(t, component.Name)
		assert.NotEmpty(t, component.Version)
		assert.NotEmpty(t, component.Copyright)
		assert.NotEmpty(t, component.LicenceName)
		assert.NotEmpty(t, component.LicenceText)
	}
}

func TestComponentVersionsMatchShippedFiles(t *testing.T) {
	byID := componentsByID(t)

	three, ok := byID["three"]
	require.True(t, ok, "manifest missing three")
	core := assetByName(t, "three.core.min.js")
	revision, ok := threeRevision(core.Data)
	require.True(t, ok, "could not read REVISION from shipped three.core.min.js")
	assert.Equal(t, revision, threeRevisionFromVersion(three.Version), "listed three version %q does not match shipped revision %q", three.Version, revision)

	daisy, ok := byID["daisyui"]
	require.True(t, ok, "manifest missing daisyui")
	css := assetByName(t, "daisyui.css")
	assert.Contains(t, string(css.Data), "daisyUI "+daisy.Version, "listed daisyUI version does not match shipped daisyui.css")
}

func TestAssetsWithLicenceHeaderAreAttributed(t *testing.T) {
	for _, asset := range All() {
		if asset.Component != "" {
			continue
		}
		text := string(asset.Data)
		if strings.HasPrefix(text, "// SPDX-License-Identifier: GPL-3.0-or-later") {
			// First-party files that load the GPL engine carry their own licence line.
			continue
		}
		for _, marker := range []string{"Copyright (c)", "Copyright ©", "Copyright 2010-", "SPDX-License-Identifier", "MIT License", "Apache License"} {
			if strings.Contains(text, marker) {
				t.Errorf("asset %q carries licence marker %q but no Component", asset.Name, marker)
			}
		}
	}
}
