package main

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/models"
)

func fmtModelControlFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func modelControlMateNames(ids []string) string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		name := id
		if mate, ok := models.ByID(id); ok && mate.Name != "" {
			name = mate.Name
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

// modelControlBlocks returns the rendered parameter block per declared control,
// keyed in rendered order.
func modelControlBlocks(body string) ([]string, []string) {
	marker := regexp.MustCompile(`<div class="space-y-1" data-parameter="`)
	locs := marker.FindAllStringIndex(body, -1)
	statusPos := strings.Index(body, `id="model-customize-status"`)
	blocks := make([]string, 0, len(locs))
	names := make([]string, 0, len(locs))
	nameRe := regexp.MustCompile(`data-parameter="([^"]+)"`)
	for i, loc := range locs {
		end := len(body)
		if statusPos > loc[0] {
			end = statusPos
		}
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := body[loc[0]:end]
		blocks = append(blocks, block)
		if match := nameRe.FindStringSubmatch(block); len(match) == 2 {
			names = append(names, match[1])
		}
	}
	return names, blocks
}

func TestModelsRoute_EachDetailShowsItsDeclaredControls(t *testing.T) {
	mux := newModelsPageTestMux(t)
	cookie := modelsPageTestCookie(t, "alice")

	total := 0
	withoutParameters := map[string]bool{}
	fixedNotes := map[string]bool{}
	for _, enclosure := range models.Enclosures() {
		for _, model := range enclosure.Models {
			total += 1
			rec := modelsPageTestGet(mux, "/models/"+model.ID, cookie)
			require.Equal(t, http.StatusOK, rec.Code, "GET /models/%s", model.ID)
			body := rec.Body.String()

			names, blocks := modelControlBlocks(body)
			require.Len(t, blocks, len(model.Parameters), "%s: rendered control count must match declared parameters", model.ID)
			for i, parameter := range model.Parameters {
				require.Less(t, i, len(names))
				assert.Equal(t, parameter.Name, names[i], "%s: control order", model.ID)
				block := blocks[i]
				def := fmtModelControlFloat(parameter.Default)
				min := fmtModelControlFloat(parameter.Min)
				max := fmtModelControlFloat(parameter.Max)
				step := fmtModelControlFloat(parameter.Step)

				assert.Contains(t, block, parameter.Label, "%s/%s label", model.ID, parameter.Name)
				assert.Contains(t, block, parameter.Measure, "%s/%s measuring text", model.ID, parameter.Name)
				assert.Contains(t, block, parameter.Unit, "%s/%s unit", model.ID, parameter.Name)
				assert.Contains(t, block,
					`<input id="param-`+parameter.Name+`" name="`+parameter.Name+`" type="number" class="input input-bordered w-32" value="`+def+`" data-default="`+def+`" min="`+min+`" max="`+max+`" step="`+step+`" autocomplete="off" disabled>`,
					"%s/%s input bounds/step/default", model.ID, parameter.Name)
				assert.Contains(t, block, `data-param-reset="`+parameter.Name+`" disabled`, "%s/%s reset button", model.ID, parameter.Name)
				assert.Contains(t, block, `id="param-`+parameter.Name+`-error"`, "%s/%s inline error slot", model.ID, parameter.Name)

				mates := modelControlMateNames(parameter.Mates)
				assert.Contains(t, block, `data-mates="`+mates+`"`, "%s/%s mates attribute", model.ID, parameter.Name)
				if mates == "" {
					assert.NotContains(t, block, "Use the same value on:", "%s/%s unexpected mates text", model.ID, parameter.Name)
				} else {
					assert.Contains(t, block, "Use the same value on: "+mates, "%s/%s mates text", model.ID, parameter.Name)
				}
			}

			if len(model.Parameters) == 0 {
				withoutParameters[model.ID] = true
				require.NotEmpty(t, model.NoParametersNote, "%s has neither parameters nor a no-parameters note", model.ID)
				assert.Contains(t, body, `id="model-parameters-note"`, "%s", model.ID)
				assert.Contains(t, body, model.NoParametersNote, "%s no-parameters note", model.ID)
				assert.NotContains(t, body, `type="number"`, "%s must not render number controls", model.ID)
				assert.NotContains(t, body, `id="model-parameters-reset-all"`, "%s must not render Reset all", model.ID)
			}
			if model.FixedNote != "" {
				fixedNotes[model.ID] = true
				assert.Contains(t, body, `id="model-parameters-fixed"`, "%s", model.ID)
				assert.Contains(t, body, model.FixedNote, "%s fixed note", model.ID)
			} else {
				assert.NotContains(t, body, `id="model-parameters-fixed"`, "%s unexpected fixed note", model.ID)
			}
		}
	}
	require.Equal(t, 18, total, "catalogue page count changed")
	assert.Equal(t, 6, len(withoutParameters), "exactly six models have no parameters")
	for _, id := range []string{"feet", "port_blank", "hub_lid_humid", "pot_sensor_lid", "cable_blank", "power_blank"} {
		assert.True(t, withoutParameters[id], "%s must say it has no adjustable sizes", id)
	}
	assert.Equal(t, 3, len(fixedNotes), "fixed statements are present where declared")
	for _, id := range []string{"pot_sensor_box", "hub_body", "hub_body_terminal"} {
		assert.True(t, fixedNotes[id], "%s must state its fixed parts", id)
	}
}
