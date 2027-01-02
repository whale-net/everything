package pages

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/ui/components"
	"github.com/whale-net/everything/libs/go/htmxui"
)

func renderModelsCataloguePageForTest(t *testing.T, data ModelsPageData) string {
	t.Helper()
	var buf strings.Builder
	if err := ModelsPage(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render ModelsPage: %v", err)
	}
	return buf.String()
}

func renderModelDetailPageForTest(t *testing.T, data ModelDetailPageData) string {
	t.Helper()
	var buf strings.Builder
	if err := ModelDetailPage(data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render ModelDetailPage: %v", err)
	}
	return buf.String()
}

func TestModelsPageRendersGroupingAndPartFields(t *testing.T) {
	data := ModelsPageData{
		Title:    "3D models · LeafLab",
		Username: "alice",
		Themes:   htmxui.Themes,
		Enclosures: []ModelPageEnclosure{
			{
				ID:    "sensor_hub",
				Name:  "Sensor hub",
				Holds: "A BME280 humidity pod and a TCA9548A mux on the same carrier",
				Models: []ModelPagePart{
					{
						ID:           "hub_body_terminal",
						Name:         "Sensor hub body (terminal block)",
						Description:  "Hub body with a screw-terminal block cutout.",
						Quantity:     "1",
						QuantityNote: "Alternative to hub_body — print one of the two.",
						Alternative:  true,
						Orientation:  "Bottom down",
						Supports:     "None",
						Material:     "PLA or PETG",
						Hardware:     []string{"M3 self-tapping screws"},
						Href:         "/models/hub_body_terminal",
					},
					{
						ID:           "hub_body",
						Name:         "Sensor hub body",
						Description:  "Default hub body.",
						Quantity:     "1",
						QuantityNote: "Alternative to hub_body_terminal — print one of the two.",
						Alternative:  true,
						Orientation:  "Bottom down",
						Supports:     "None",
						Material:     "PLA or PETG",
						Hardware:     []string{"None"},
						Href:         "/models/hub_body",
					},
				},
			},
			{
				ID:    "breakout_carrier",
				Name:  "Perfboard breakout carrier",
				Holds: "A bought 2 × 8 cm strip perfboard",
				Models: []ModelPagePart{
					{
						ID:           "perfboard",
						Name:         "Perfboard reference",
						Description:  "Reference model of a bought strip perfboard.",
						Quantity:     "Not printed (reference)",
						QuantityNote: "Fit and reference model of a bought 2 × 8 cm strip perfboard, not a part to print.",
						Reference:    true,
						Orientation:  "Flat",
						Supports:     "None",
						Material:     "PLA or PETG",
						Hardware:     []string{"2 × 8 cm strip perfboard"},
						Href:         "/models/perfboard",
					},
				},
			},
		},
	}

	body := renderModelsCataloguePageForTest(t, data)

	for _, want := range []string{
		`data-enclosure="sensor_hub"`,
		`data-enclosure="breakout_carrier"`,
		"Sensor hub",
		"A BME280 humidity pod and a TCA9548A mux on the same carrier",
		"Perfboard breakout carrier",
		"A bought 2 × 8 cm strip perfboard",
		"Sensor hub body (terminal block)",
		"Hub body with a screw-terminal block cutout.",
		"Alternative to hub_body — print one of the two.",
		"Alternative",
		"Not printed (reference)",
		"Fit and reference model of a bought 2 × 8 cm strip perfboard, not a part to print.",
		"Fit and reference model, not a part to print",
		`href="/models/hub_body_terminal"`,
		`href="/models/hub_body"`,
		`href="/models/perfboard"`,
	} {
		assert.Contains(t, body, want)
	}
	for _, card := range regexp.MustCompile(`(?s)<article[^>]*data-model-id="[^"]+"[^>]*>(.*?)</article>`).FindAllStringSubmatch(body, -1) {
		assert.Contains(t, card[1], "Print orientation")
		assert.Contains(t, card[1], "Supports")
		assert.Contains(t, card[1], "Material")
		assert.Contains(t, card[1], "Non-printed hardware")
	}
	assert.NotContains(t, body, `id="model-viewer"`, "the list must not mount the 3D viewer")
}

func TestModelsPageRendersFamilySectionsAndGalleryScript(t *testing.T) {
	data := ModelsPageData{
		Title:            "3D models · LeafLab",
		Username:         "alice",
		Themes:           htmxui.Themes,
		GalleryScriptURL: "/models/assets/v1/model_gallery.js",
		Enclosures: []ModelPageEnclosure{
			{
				ID:    "breakout_box",
				Name:  "Breakout boxes",
				Holds: "Breakouts",
				Families: []ModelPageFamily{
					{
						Name: "Mux",
						Models: []ModelPagePart{
							{ID: "mux_box", Name: "Mux box body", Href: "/models/mux_box", STLURL: "/models/assets/v1/mux_box.stl"},
							{ID: "mux_lid", Name: "Mux lid", Href: "/models/mux_lid", STLURL: "/models/assets/v1/mux_lid.stl"},
						},
					},
					{
						Name: "Sensor",
						Models: []ModelPagePart{
							{ID: "sensor_box", Name: "Sensor box body", Href: "/models/sensor_box", STLURL: "/models/assets/v1/sensor_box.stl"},
						},
					},
				},
			},
		},
	}

	body := renderModelsCataloguePageForTest(t, data)

	assert.Contains(t, body, `data-family="Mux"`)
	assert.Contains(t, body, `data-family="Sensor"`)
	assert.Contains(t, body, `<h3 class="text-lg font-semibold">Mux</h3>`)
	assert.Contains(t, body, `<h3 class="text-lg font-semibold">Sensor</h3>`)
	mux := strings.Index(body, `data-family="Mux"`)
	sensor := strings.Index(body, `data-family="Sensor"`)
	muxBox := strings.Index(body, `data-model-id="mux_box"`)
	muxLid := strings.Index(body, `data-model-id="mux_lid"`)
	sensorBox := strings.Index(body, `data-model-id="sensor_box"`)
	require.True(t, mux < muxBox && muxBox < muxLid && muxLid < sensor && sensor < sensorBox, "models must render under their family heading in order")
	assert.Contains(t, body, `<script type="module" src="/models/assets/v1/model_gallery.js"></script>`)
	assert.Contains(t, body, `data-model-thumb`)
	assert.Contains(t, body, `data-stl-url="/models/assets/v1/mux_box.stl"`)
	assert.Contains(t, body, "3D preview", "server-rendered placeholder must exist without JS")
}

func TestModelDetailPageRendersDownloadViewerAndSiblings(t *testing.T) {
	data := ModelDetailPageData{
		Title:          "Mux box body · 3D models · LeafLab",
		Username:       "alice",
		Themes:         htmxui.Themes,
		EnclosureName:  "Breakout boxes",
		EnclosureHolds: "TCA9548A multiplexer and breakouts",
		Model: ModelPagePart{
			ID:          "mux_box",
			Name:        "Mux box body",
			Description: "Mux enclosure body with four bosses.",
			Quantity:    "1 per mux build",
			Orientation: "Bottom down",
			Supports:    "None",
			Material:    "PLA or PETG",
			Hardware:    []string{"TCA9548A I2C mux (HW-617)"},
			Href:        "/models/mux_box",
			STLURL:      "/models/assets/v1/mux_box.stl",
			STLFileName: "leaflab-mux_box.stl",
		},
		Siblings: []ModelPagePart{
			{ID: "mux_lid", Name: "Mux lid", Href: "/models/mux_lid"},
		},
		ViewerScriptURL: "/models/assets/v1/model_viewer.js",
	}

	body := renderModelDetailPageForTest(t, data)

	for _, want := range []string{
		"Mux box body",
		"Mux enclosure body with four bosses.",
		"1 per mux build",
		"Breakout boxes",
		"TCA9548A multiplexer and breakouts",
		"Bottom down",
		"PLA or PETG",
		"TCA9548A I2C mux (HW-617)",
		`href="/models/assets/v1/mux_box.stl"`,
		`download="leaflab-mux_box.stl"`,
		"Download STL",
		"Mux lid",
		`href="/models/mux_lid"`,
		"Other parts in Breakout boxes",
	} {
		assert.Contains(t, body, want)
	}
	assert.Contains(t, body, `href="/models"`, "detail must link back to the list")
	assert.Contains(t, body, "Back to all models")

	viewer := regexp.MustCompile(`(?s)<div[^>]*id="model-viewer"[^>]*>`).FindString(body)
	require.NotEmpty(t, viewer, "detail must include a viewer mount point")
	assert.Contains(t, viewer, "hidden", "viewer mount must be hidden until a script enables it")
	assert.Contains(t, viewer, `data-stl-url="/models/assets/v1/mux_box.stl"`)
	assert.Contains(t, viewer, `data-model-name="Mux box body"`)
	assert.Contains(t, body, `<script type="module" src="/models/assets/v1/model_viewer.js"></script>`, "detail must load the viewer module")
	for _, id := range []string{"model-viewer-status", "model-viewer-size", "model-viewer-reset", "model-viewer-error", "model-viewer-fallback"} {
		assert.Contains(t, body, `id="`+id+`"`, "detail must include viewer element %s", id)
	}
	assert.Contains(t, body, "data-model-customizer", "detail must include the size customizer section")
}

func TestModelDetailPageDownloadStaysUsableWithoutViewerScript(t *testing.T) {
	data := ModelDetailPageData{
		Title:    "Mux box body · 3D models · LeafLab",
		Username: "alice",
		Themes:   htmxui.Themes,
		Model: ModelPagePart{
			ID:          "mux_box",
			Name:        "Mux box body",
			STLURL:      "/models/assets/v1/mux_box.stl",
			STLFileName: "leaflab-mux_box.stl",
		},
		// ViewerScriptURL empty models a browser that blocks or cannot load the viewer.
	}

	body := renderModelDetailPageForTest(t, data)

	download := regexp.MustCompile(`<a[^>]*>Download STL</a>`).FindString(body)
	require.NotEmpty(t, download, "download action must stay server-rendered without scripts")
	assert.Contains(t, download, `href="/models/assets/v1/mux_box.stl"`)
	assert.Contains(t, download, `download="leaflab-mux_box.stl"`)
	for _, forbidden := range []string{"hidden", "disabled", "aria-disabled", "onclick", "style="} {
		assert.NotContains(t, strings.ToLower(download), forbidden, "download action must remain enabled")
	}
	assert.NotContains(t, body, `src="/models/assets/v1/model_viewer.js"`, "empty ViewerScriptURL must not load the viewer")
	assert.Contains(t, body, `id="model-viewer-fallback"`, "server-rendered fallback must remain")
	assert.Contains(t, body, "The interactive 3D preview could not load. The STL download above still works.")
}

func TestModelDetailPageViewerLoadsNoEngineOrWorkerAsset(t *testing.T) {
	data := ModelDetailPageData{
		Title:    "Mux box body · 3D models · LeafLab",
		Username: "alice",
		Themes:   htmxui.Themes,
		Model: ModelPagePart{
			ID:          "mux_box",
			Name:        "Mux box body",
			STLURL:      "/models/assets/v1/mux_box.stl",
			STLFileName: "leaflab-mux_box.stl",
		},
		ViewerScriptURL: "/models/assets/v1/model_viewer.js",
	}

	body := renderModelDetailPageForTest(t, data)

	assert.Contains(t, body, `<script type="module" src="/models/assets/v1/model_viewer.js"></script>`)
	lower := strings.ToLower(body)
	for _, forbidden := range []string{
		".wasm",
		"openscad",
		"model_renderer",
		"scad_bundle",
		".worker",
		"worker.js",
		"new worker",
		"sharedarraybuffer",
	} {
		assert.NotContains(t, lower, forbidden, "detail page must reference no engine, wasm or worker asset")
	}
	for _, tag := range regexp.MustCompile(`<script\b[^>]*>`).FindAllString(body, -1) {
		assert.Contains(t, tag, "/models/assets/", "script %s must be a self-hosted model asset", tag)
	}
}

func TestModelNotFoundPageRendersPlain404MessageAndBackLink(t *testing.T) {
	var buf strings.Builder
	err := ModelNotFoundPage(ModelsPageData{
		Title:    "Model not found · 3D models · LeafLab",
		Username: "alice",
		Themes:   htmxui.Themes,
	}).Render(context.Background(), &buf)
	require.NoError(t, err)
	body := buf.String()
	assert.Contains(t, body, "Model not found")
	assert.Contains(t, body, "There is no model with that id in the LeafLab catalogue.")
	assert.Contains(t, body, `href="/models"`)
	assert.NotContains(t, body, "Download STL")
}

func TestLeafLabNavIncludesModelsEntry(t *testing.T) {
	var buf strings.Builder
	ctx := templ.WithChildren(context.Background(), templ.Raw("<p>page</p>"))
	require.NoError(t, components.Layout(components.LayoutData{Title: "LeafLab"}).Render(ctx, &buf))
	assert.Contains(t, buf.String(), `href="/models">3D models</a>`)
}
