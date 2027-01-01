package modelassets

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEngineAssetsRegisteredUnmodified(t *testing.T) {
	js := assetByName(t, "openscad.js")
	wasm := assetByName(t, "openscad.wasm")

	assert.Equal(t, contentTypeJS, js.ContentType)
	assert.Equal(t, contentTypeWasm, wasm.ContentType)
	assert.Equal(t, engineComponentID, js.Component)
	assert.Equal(t, engineComponentID, wasm.Component)
	assert.True(t, strings.Contains(string(js.Data), "OpenSCAD"), "openscad.js is not the OpenSCAD loader")
	require.Greater(t, len(wasm.Data), 1<<20)
	assert.Equal(t, "\x00asm", string(wasm.Data[:4]), "openscad.wasm is not a wasm binary")
}

func TestEngineManifestMatchesPinnedVersionAndSources(t *testing.T) {
	manifest := mustEngineManifest()
	assert.Equal(t, openscadVersionPinned, manifest.OpenSCADVersion)
	assert.NotEmpty(t, manifest.EngineSHA256)
	assert.Contains(t, manifest.Notice, "OpenSCAD, unmodified upstream build")
	require.Len(t, manifest.SourceLinks, 3)
	for _, link := range manifest.SourceLinks {
		assert.NotEmpty(t, link.Label)
		assert.True(t, strings.HasPrefix(link.URL, "https://github.com/openscad/"), "source link %q is not an OpenSCAD upstream URL", link.URL)
	}
}
