// Package modelassets owns the versioned, self-hosted asset registry served
// to the LeafLab models pages.
package modelassets

import (
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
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

//go:embed tailwind.css
var tailwindCSS []byte

//go:embed theme.js
var themeJS []byte

//go:embed model_viewer.js
var modelViewerJS []byte

//go:embed model_gallery.js
var modelGalleryJS []byte

//go:embed model_scene.js
var modelSceneJS []byte

//go:embed model_renderer.js
var modelRendererJS []byte

//go:embed model_customize.js
var modelCustomizeJS []byte

//go:embed openscad_worker.js
var openscadWorkerJS []byte

//go:embed three.module.min.js
var threeModuleJS []byte

//go:embed three.core.min.js
var threeCoreJS []byte

//go:embed STLLoader.js
var threeSTLLoaderJS []byte

//go:embed OrbitControls.js
var threeOrbitControlsJS []byte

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
	verifyPinnedVersions()
	assets = buildAssets()
	version = versionOf(assets)
}

// verifyPinnedVersions refuses vendored assets whose embedded version no
// longer matches MODULE.bazel, so an upgrade cannot ship a mismatch.
func verifyPinnedVersions() {
	if !strings.Contains(string(daisyUICSS), "daisyUI "+daisyUIVersionPinned) {
		panic("modelassets: vendored daisyui.css does not match pinned DAISYUI_VERSION " + daisyUIVersionPinned)
	}
	if !strings.Contains(string(tailwindCSS), "tailwindcss v"+tailwindVersionPinned) {
		panic("modelassets: compiled tailwind.css does not match pinned TAILWIND_VERSION " + tailwindVersionPinned)
	}
	want := threeRevisionFromVersion(threeVersionPinned)
	if got, ok := threeRevision(threeCoreJS); !ok || got != want {
		panic(fmt.Sprintf("modelassets: vendored three.core.min.js revision %q does not match pinned THREE_VERSION %q (revision %q)", got, threeVersionPinned, want))
	}
}

// threeRevisionFromVersion maps an npm three version (0.<revision>.0) to the
// REVISION string compiled into the shipped build.
func threeRevisionFromVersion(version string) string {
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return ""
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil {
		return ""
	}
	return strconv.Itoa(n)
}

var (
	threeRevisionExport = regexp.MustCompile(`([A-Za-z0-9_$]+) as REVISION`)
	threeRevisionRegexp = regexp.MustCompile(`(?:const |let |var )?([A-Za-z0-9_$]+)\s*=\s*"([0-9]+)"`)
)

// threeRevision reads the minified REVISION export out of three.core.min.js.
func threeRevision(data []byte) (string, bool) {
	export := threeRevisionExport.FindSubmatch(data)
	if export == nil {
		return "", false
	}
	ident := string(export[1])
	for _, match := range threeRevisionRegexp.FindAllSubmatch(data, -1) {
		if string(match[1]) == ident {
			return string(match[2]), true
		}
	}
	return "", false
}

func buildAssets() []Asset {
	list := []Asset{
		{Name: "daisyui.css", ContentType: contentTypeCSS, Component: "daisyui", Data: daisyUICSS},
		{Name: "tailwind.css", ContentType: contentTypeCSS, Component: "tailwindcss", Data: tailwindCSS},
		{Name: "themes.css", ContentType: contentTypeCSS, Data: []byte(htmxui.ThemesCSS)},
		{Name: "theme.js", ContentType: contentTypeJS, Data: themeJS},
		{Name: "model_viewer.js", ContentType: contentTypeJS, Data: modelViewerJS},
		{Name: "model_gallery.js", ContentType: contentTypeJS, Data: modelGalleryJS},
		{Name: "model_scene.js", ContentType: contentTypeJS, Data: modelSceneJS},
		{Name: "model_renderer.js", ContentType: contentTypeJS, Data: modelRendererJS},
		{Name: "model_customize.js", ContentType: contentTypeJS, Data: modelCustomizeJS},
		{Name: "openscad_worker.js", ContentType: contentTypeJS, Data: openscadWorkerJS},
		{Name: "three.module.min.js", ContentType: contentTypeJS, Component: "three", Data: threeModuleJS},
		{Name: "three.core.min.js", ContentType: contentTypeJS, Component: "three", Data: threeCoreJS},
		{Name: "STLLoader.js", ContentType: contentTypeJS, Component: "three", Data: threeSTLLoaderJS},
		{Name: "OrbitControls.js", ContentType: contentTypeJS, Component: "three", Data: threeOrbitControlsJS},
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
	list = append(list, scadBundleAssets()...)
	list = append(list, engineAssets()...)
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
