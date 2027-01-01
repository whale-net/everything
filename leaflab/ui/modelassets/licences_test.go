package modelassets

import (
	"crypto/sha256"
	"encoding/hex"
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

// unpinnedEngineLibraries are cloned from default branches by the
// openscad-wasm Makefile at 225b86a01, so their listed version is the
// best-known one, not a pin.
var unpinnedEngineLibraries = []string{
	"cairo", "libffi", "eigen", "fontconfig", "freetype", "harfbuzz",
	"libexpat", "liblzma", "libzip", "zlib", "libxml2", "doubleconversion",
}

func TestUnpinnedEngineLibrariesAreMarkedBestKnown(t *testing.T) {
	byID := componentsByID(t)
	unpinned := map[string]bool{}
	for _, id := range unpinnedEngineLibraries {
		unpinned[id] = true
		library, ok := byID[id]
		require.True(t, ok, "manifest missing engine library %q", id)
		assert.True(t, library.VersionBestKnown, "library %q is unpinned upstream and must be marked version_best_known", id)
	}
	for _, component := range Components() {
		if unpinned[component.ID] {
			continue
		}
		assert.False(t, component.VersionBestKnown, "component %q is pinned and must not be marked best-known", component.ID)
	}
}

func TestEngineNoticeDoesNotClaimRetiredSourceTarball(t *testing.T) {
	for _, component := range Components() {
		assert.NotContains(t, component.LicenceText, "openscad-source.tar.gz", "component %q still claims the retired source tarball", component.ID)
	}
	engine := componentsByID(t)[engineComponentID]
	assert.Contains(t, engine.LicenceText, "release source archive")
	assert.Contains(t, engine.LicenceText, "openscad-wasm build scripts")
	assert.Contains(t, engine.LicenceText, "/models/licences")
}

func TestEngineNoticeNamesWhatEachSHA256Hashes(t *testing.T) {
	engine := componentsByID(t)[engineComponentID]
	assert.Equal(t, mustEngineManifest().EngineSHA256, engine.SHA256)
	assert.Contains(t, engine.SHA256Subject, "WebAssembly-web.zip", "engine sha256 must say it hashes the upstream release archive")
	assert.Equal(t, servedWasmSHA256(), engine.ServedWASMSHA256, "served openscad.wasm sha256 must hash the embedded wasm")
	assert.Len(t, engine.ServedWASMSHA256, 64)
}

// TestServedWASMSHA256VerifiesServedAsset hashes the bytes the asset registry
// serves, independently of servedWasmSHA256, so the displayed digest really
// verifies the file a browser downloads.
func TestServedWASMSHA256VerifiesServedAsset(t *testing.T) {
	engine := componentsByID(t)[engineComponentID]
	wasm := assetByName(t, "openscad.wasm")
	sum := sha256.Sum256(wasm.Data)
	assert.Equal(t, hex.EncodeToString(sum[:]), engine.ServedWASMSHA256, "displayed served-wasm sha256 must match the bytes served from /models/assets/")
	assert.NotEqual(t, engine.SHA256, engine.ServedWASMSHA256, "upstream release archive sha256 and served wasm sha256 are different artefacts")
}

// TestEngineSourceLinksPointAtServedSources checks the notice points at the
// upstream release source archive and the openscad-wasm build scripts at the
// pinned commit, since openscad-source.tar.gz is no longer published.
func TestEngineSourceLinksPointAtServedSources(t *testing.T) {
	engine := componentsByID(t)[engineComponentID]
	var urls []string
	for _, link := range engine.SourceLinks {
		urls = append(urls, link.URL)
	}
	joined := strings.Join(urls, "\n")
	assert.Contains(t, joined, "openscad/releases/download/openscad-"+openscadVersionPinned+"/", "source links must include the OpenSCAD release source archive")
	assert.Contains(t, joined, "openscad-wasm/blob/225b86a01/", "source links must include the openscad-wasm build scripts at the pinned commit")
	assert.Contains(t, engine.LicenceText, "release source archive")
	assert.Contains(t, engine.LicenceText, "openscad-wasm build scripts at the pinned commit")
}
