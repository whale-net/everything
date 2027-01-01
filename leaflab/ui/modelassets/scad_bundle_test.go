package modelassets

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/models"
)

var scadIncludeRE = regexp.MustCompile(`(?m)^\s*(?:include|use)\s*<([^>]+)>`)

func TestScadBundlesCarryEveryModelScriptAndParameters(t *testing.T) {
	scripts := models.Scripts()
	bundleCount := 0

	for _, enclosure := range models.Enclosures() {
		for _, model := range enclosure.Models {
			bundleCount++
			asset := assetByName(t, model.ID+".scad.json")
			assert.Equal(t, "", asset.Component, "%s must be first-party", asset.Name)
			assert.True(t, strings.HasPrefix(asset.ContentType, "application/json"), "%s content type", asset.Name)
			assert.NotContains(t, asset.Name, "/", "asset names stay flat under the versioned path")

			var bundle ScadBundle
			require.NoErrorf(t, json.Unmarshal(asset.Data, &bundle), "bundle for %s", model.ID)
			assert.Equalf(t, model.ScriptPath, bundle.Main, "bundle main for %s", model.ID)

			wantPaths := append([]string{model.ScriptPath}, model.ScriptDeps...)
			assert.Lenf(t, bundle.Files, len(wantPaths), "bundle %s must hold exactly its script tree", model.ID)
			for _, p := range wantPaths {
				want, err := fs.ReadFile(scripts, p)
				require.NoErrorf(t, err, "reading packaged script %s", p)
				got, ok := bundle.Files[p]
				require.Truef(t, ok, "bundle %s missing %s", model.ID, p)
				assert.Equalf(t, string(want), got, "bundle %s content of %s", model.ID, p)
			}

			wantParams := model.Parameters
			if wantParams == nil {
				wantParams = []models.Parameter{}
			}
			assert.Equalf(t, wantParams, bundle.Parameters, "bundle %s parameters", model.ID)

			// Relative includes must resolve to another file in the same bundle.
			for filePath, text := range bundle.Files {
				for _, match := range scadIncludeRE.FindAllStringSubmatch(text, -1) {
					target := path.Clean(path.Join(path.Dir(filePath), match[1]))
					assert.Containsf(t, bundle.Files, target, "bundle %s: %s includes missing %s", model.ID, filePath, target)
				}
			}
		}
	}

	require.Greater(t, bundleCount, 0)
	assetBundles := 0
	for _, asset := range All() {
		if strings.HasSuffix(asset.Name, ".scad.json") {
			assetBundles++
		}
	}
	assert.Equal(t, bundleCount, assetBundles, "one bundle asset per catalogue model")
}

func TestFirstPartyEngineLoadersStartWithGPLSPDX(t *testing.T) {
	const spdx = "// SPDX-License-Identifier: GPL-3.0-or-later"
	checked := 0
	for _, asset := range All() {
		if asset.Component != "" || !strings.HasPrefix(asset.ContentType, "text/javascript") {
			continue
		}
		text := string(asset.Data)
		if !strings.Contains(text, "openscad.js") && !strings.Contains(text, "openscad_worker.js") {
			continue
		}
		checked++
		firstLine := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
		assert.Equalf(t, spdx, firstLine, "%s loads the GPL engine and must start with its SPDX line", asset.Name)
	}
	require.GreaterOrEqual(t, checked, 2, "expected the worker and renderer to load the engine")
}
