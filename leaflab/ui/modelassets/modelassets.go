// Package modelassets owns the versioned, self-hosted asset registry served
// to the LeafLab models pages.
package modelassets

import (
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"sync"

	"github.com/whale-net/everything/leaflab/models"
	"github.com/whale-net/everything/libs/go/htmxui"
)

const (
	contentTypeCSS = "text/css; charset=utf-8"
	contentTypeJS  = "text/javascript; charset=utf-8"
	contentTypeSTL = "model/stl"
)

//go:embed daisyui.css
var daisyUICSS []byte

//go:embed theme.js
var themeJS []byte

// Asset is one file served under /models/assets/{version}/{name}. Component
// is empty for first-party files and names the third-party component
// otherwise (for example "daisyui").
type Asset struct {
	Name        string
	ContentType string
	Component   string
	Data        []byte
}

var (
	assetsOnce sync.Once
	assets     []Asset
	version    string
)

func load() {
	assets = buildAssets()
	version = versionOf(assets)
}

func buildAssets() []Asset {
	list := []Asset{
		{Name: "daisyui.css", ContentType: contentTypeCSS, Component: "daisyui", Data: daisyUICSS},
		{Name: "themes.css", ContentType: contentTypeCSS, Data: []byte(htmxui.ThemesCSS)},
		{Name: "theme.js", ContentType: contentTypeJS, Data: themeJS},
	}
	for _, enclosure := range models.Enclosures() {
		for _, model := range enclosure.Models {
			data, ok := models.STL(model.ID)
			if !ok {
				panic("modelassets: missing default STL for model " + model.ID)
			}
			list = append(list, Asset{
				Name:        model.ID + ".stl",
				ContentType: contentTypeSTL,
				Data:        data,
			})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// versionOf hashes the sorted asset names and bytes into a short bundle
// version. Order is canonical so only a name or content change moves it.
func versionOf(list []Asset) string {
	sorted := make([]Asset, len(list))
	copy(sorted, list)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	h := sha256.New()
	var size [8]byte
	for _, asset := range sorted {
		binary.BigEndian.PutUint64(size[:], uint64(len(asset.Name)))
		h.Write(size[:])
		h.Write([]byte(asset.Name))
		binary.BigEndian.PutUint64(size[:], uint64(len(asset.Data)))
		h.Write(size[:])
		h.Write(asset.Data)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// All returns every asset in the registry.
func All() []Asset {
	assetsOnce.Do(load)
	out := make([]Asset, len(assets))
	copy(out, assets)
	return out
}

// Lookup returns the asset named name for version, or false when the
// version is unknown or outdated, or the name is unknown.
func Lookup(requestVersion, name string) (Asset, bool) {
	assetsOnce.Do(load)
	if requestVersion != version {
		return Asset{}, false
	}
	for _, asset := range assets {
		if asset.Name == name {
			return asset, true
		}
	}
	return Asset{}, false
}

// Version returns the content-derived bundle version for the registry.
func Version() string {
	assetsOnce.Do(load)
	return version
}

// URL returns the versioned URL for name.
func URL(name string) string {
	assetsOnce.Do(load)
	return "/models/assets/" + version + "/" + name
}
