package pages

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/libs/go/htmxui"
)

func renderModelParametersDetailPageForTest(t *testing.T, data ModelDetailPageData) string {
	t.Helper()
	data.Title = data.Title + " · 3D models · LeafLab"
	data.Themes = htmxui.Themes
	data.ViewerScriptURL = "/models/assets/v1/model_viewer.js"
	data.CustomizeScriptURL = "/models/assets/v1/model_customize.js"
	data.AssetBase = "/models/assets/v1/"
	return renderModelDetailPageForTest(t, data)
}

func TestModelParametersRendersBoundsUnitsMeasuresMatesAndReset(t *testing.T) {
	data := ModelDetailPageData{
		Model: ModelPagePart{
			ID:          "mux_box",
			Name:        "Mux box body",
			Description: "Mux enclosure body.",
			STLURL:      "/models/assets/v1/mux_box.stl",
			STLFileName: "leaflab-mux_box.stl",
		},
		Parameters: []ModelParameterView{
			{
				Name:    "mux_board_l",
				Label:   "Mux board length along its long edge",
				Measure: "Put calipers along the long edge of the TCA9548A board.",
				Unit:    "mm",
				Default: 31.5,
				Min:     24,
				Max:     40,
				Step:    0.1,
				Mates:   []string{"Mux lid"},
			},
			{
				Name:    "mux_hole_inset",
				Label:   "Mux board hole inset from a corner",
				Measure: "Put calipers from a corner to the mounting hole.",
				Unit:    "mm",
				Default: 4.5,
				Min:     3,
				Max:     6,
				Step:    0.5,
			},
		},
	}

	body := renderModelParametersDetailPageForTest(t, data)

	assert.Contains(t, body, `data-model-customizer`)
	assert.Contains(t, body, `data-model-id="mux_box"`)
	assert.Equal(t, 2, strings.Count(body, `data-parameter="`), "exactly the declared controls")
	assert.Contains(t, body,
		`<input id="param-mux_board_l" name="mux_board_l" type="number" class="input input-bordered w-32" value="31.5" data-default="31.5" min="24" max="40" step="0.1" autocomplete="off" disabled>`)
	assert.Contains(t, body, `<label class="font-medium" for="param-mux_board_l">Mux board length along its long edge</label>`)
	assert.Contains(t, body, `Put calipers along the long edge of the TCA9548A board.`)
	assert.Contains(t, body, `<span class="text-sm text-base-content/70">mm</span>`)
	assert.Contains(t, body, `data-mates="Mux lid"`)
	assert.Contains(t, body, `Use the same value on: Mux lid`)
	assert.Contains(t, body, `data-param-reset="mux_board_l" disabled`)
	assert.Contains(t, body, `id="param-mux_board_l-error"`)
	assert.Contains(t, body, `data-mates=""`)
	assert.Contains(t, body, `<button id="model-parameters-reset-all" type="button" class="btn btn-ghost btn-sm" disabled>Reset all</button>`)

	for _, forbidden := range []string{"<textarea", "contenteditable", "Edit script", "code editor"} {
		assert.NotContains(t, strings.ToLower(body), strings.ToLower(forbidden), "customizer must not offer a source editor")
	}
}

func TestModelParametersShowsNoParametersAndFixedNotes(t *testing.T) {
	empty := renderModelParametersDetailPageForTest(t, ModelDetailPageData{
		Model: ModelPagePart{
			ID:          "feet",
			Name:        "Glue-in feet",
			STLURL:      "/models/assets/v1/feet.stl",
			STLFileName: "leaflab-feet.stl",
		},
		NoParametersNote: "Has no adjustable sizes: the glue-in pegs are sized for the fixed 8 mm sockets.",
	})

	assert.Contains(t, empty, `id="model-parameters-note"`)
	assert.Contains(t, empty, "Has no adjustable sizes: the glue-in pegs are sized for the fixed 8 mm sockets.")
	assert.NotContains(t, empty, `data-parameter="`)
	assert.NotContains(t, empty, `type="number"`)
	assert.NotContains(t, empty, `id="model-parameters-reset-all"`)
	assert.NotContains(t, empty, `id="model-parameters-fixed"`)

	fixed := renderModelParametersDetailPageForTest(t, ModelDetailPageData{
		Model: ModelPagePart{
			ID:          "smart_pot",
			Name:        "Smart pot",
			STLURL:      "/models/assets/v1/smart_pot.stl",
			STLFileName: "leaflab-smart_pot.stl",
		},
		Parameters: []ModelParameterView{
			{
				Name:    "liner_base_d",
				Label:   "Liner diameter at the outside base",
				Measure: "Put calipers across the outside bottom of the nursery pot liner.",
				Unit:    "mm",
				Default: 90,
				Min:     75,
				Max:     95,
				Step:    5,
				Mates:   []string{"Sensor clip"},
			},
		},
		FixedNote: "The side mux bay is fixed at 34 × 38 × 20 mm inside for the TCA9548A (HW-617), so it does not change with the liner size.",
	})

	assert.Contains(t, fixed, `id="model-parameters-fixed"`)
	assert.Contains(t, fixed, "The side mux bay is fixed at 34 × 38 × 20 mm inside for the TCA9548A (HW-617), so it does not change with the liner size.")
	assert.Contains(t, fixed, `Use the same value on: Sensor clip`)
	assert.Equal(t, 1, len(regexp.MustCompile(`data-parameter="`).FindAllString(fixed, -1)))
}

func TestModelParametersDetailPageHasCustomizerScriptOnlySelfHosted(t *testing.T) {
	body := renderModelParametersDetailPageForTest(t, ModelDetailPageData{
		Model: ModelPagePart{
			ID:          "mux_box",
			Name:        "Mux box body",
			STLURL:      "/models/assets/v1/mux_box.stl",
			STLFileName: "leaflab-mux_box.stl",
		},
	})
	require.Contains(t, body, `<script type="module" src="/models/assets/v1/model_customize.js"></script>`)
	assert.Contains(t, body, `data-default-stl-url="/models/assets/v1/mux_box.stl"`)
	assert.Contains(t, body, `id="model-download-reason"`)
	assert.Contains(t, body, `id="model-download-mates"`)
	assert.Contains(t, body, `id="model-customize-status" aria-live="polite"`)
}
