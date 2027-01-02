package modelassets

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/models"
	"github.com/whale-net/everything/libs/go/htmxbase"
	"github.com/whale-net/everything/libs/go/htmxui"
)

func assetByName(t *testing.T, name string) Asset {
	t.Helper()
	for _, asset := range All() {
		if asset.Name == name {
			return asset
		}
	}
	t.Fatalf("asset %q not in registry", name)
	return Asset{}
}

func TestRegistryAPIServesBaseAssets(t *testing.T) {
	daisy := assetByName(t, "daisyui.css")
	assert.NotEmpty(t, daisy.Data)
	assert.Equal(t, "daisyui", daisy.Component)
	assert.True(t, strings.HasPrefix(daisy.ContentType, "text/css"))

	tailwind := assetByName(t, "tailwind.css")
	assert.Equal(t, "tailwindcss", tailwind.Component)
	assert.True(t, strings.HasPrefix(tailwind.ContentType, "text/css"))
	assert.Equal(t, htmxbase.TailwindBrowserVersion, tailwindVersionPinned, "the compiled and browser Tailwind builds must match")

	themes := assetByName(t, "themes.css")
	assert.Equal(t, htmxui.ThemesCSS, string(themes.Data))
	assert.Equal(t, "", themes.Component)
	assert.True(t, strings.HasPrefix(themes.ContentType, "text/css"))

	themeJS := assetByName(t, "theme.js")
	assert.NotEmpty(t, themeJS.Data)
	assert.Equal(t, "", themeJS.Component)
	assert.True(t, strings.HasPrefix(themeJS.ContentType, "text/javascript"))
	assert.Contains(t, string(themeJS.Data), "data-htmxui-theme-storage-key")
	assert.Contains(t, string(themeJS.Data), "data-htmxui-theme-value")

	gallery := assetByName(t, "model_gallery.js")
	assert.NotEmpty(t, gallery.Data)
	assert.Equal(t, "", gallery.Component)
	assert.True(t, strings.HasPrefix(gallery.ContentType, "text/javascript"))
	assert.Contains(t, string(gallery.Data), "mountGallery")
}

func TestRegistryIncludesEveryDefaultSTL(t *testing.T) {
	seen := map[string]bool{}
	for _, asset := range All() {
		require.False(t, seen[asset.Name], "duplicate asset name %q", asset.Name)
		seen[asset.Name] = true
	}

	stlCount := 0
	for _, enclosure := range models.Enclosures() {
		for _, model := range enclosure.Models {
			name := model.ID + ".stl"
			asset := assetByName(t, name)
			want, ok := models.STL(model.ID)
			require.True(t, ok, "models.STL(%q) missing", model.ID)
			assert.Equal(t, want, asset.Data, "%s bytes differ from models.STL", name)
			assert.Equal(t, "model/stl", asset.ContentType)
			assert.Equal(t, "", asset.Component)
			stlCount++
		}
	}
	nonSTL := 0
	for _, asset := range All() {
		if !strings.HasSuffix(asset.Name, ".stl") {
			nonSTL++
		}
	}
	assert.Equal(t, len(All())-nonSTL, stlCount)
}

func TestLookupAcceptsCurrentVersionOnly(t *testing.T) {
	version := Version()
	require.NotEmpty(t, version)

	for _, asset := range All() {
		got, ok := Lookup(version, asset.Name)
		require.True(t, ok, "%s not found for current version", asset.Name)
		assert.Equal(t, asset.Data, got.Data)
	}

	_, ok := Lookup(version, "missing.js")
	assert.False(t, ok)
	_, ok = Lookup("outdated-version", "daisyui.css")
	assert.False(t, ok)
	_, ok = Lookup("", "daisyui.css")
	assert.False(t, ok)
}

func TestURLIsVersioned(t *testing.T) {
	want := "/models/assets/" + Version() + "/daisyui.css"
	assert.Equal(t, want, URL("daisyui.css"))

	prefix := "/models/assets/" + Version()
	for _, asset := range All() {
		url := URL(asset.Name)
		require.True(t, strings.HasPrefix(url, prefix+"/"), "URL %q not under %q", url, prefix)
		_, ok := Lookup(Version(), strings.TrimPrefix(url, prefix+"/"))
		assert.True(t, ok, "URL %q does not resolve through Lookup", url)
	}
}

func TestVersionChangesWhenAnyAssetChanges(t *testing.T) {
	base := All()
	require.NotEmpty(t, base)
	require.Equal(t, Version(), versionOf(base))

	for i := range base {
		changedData := make([]Asset, len(base))
		copy(changedData, base)
		changedData[i].Data = append(append([]byte(nil), base[i].Data...), byte('x'))
		assert.NotEqual(t, Version(), versionOf(changedData), "changing data of %s kept version", base[i].Name)

		changedName := make([]Asset, len(base))
		copy(changedName, base)
		changedName[i].Name = base[i].Name + ".renamed"
		assert.NotEqual(t, Version(), versionOf(changedName), "changing name of %s kept version", base[i].Name)
	}
}
