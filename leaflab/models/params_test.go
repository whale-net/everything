package models

import (
	"encoding/json"
	"io/fs"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParameterJSONShape pins the JSON contract the browser reads.
func TestParameterJSONShape(t *testing.T) {
	data, err := json.Marshal(Parameter{
		Name:    "x",
		Label:   "X",
		Measure: "Across X",
		Unit:    "mm",
		Default: 1,
		Min:     0,
		Max:     2,
		Step:    0.5,
		Mates:   []string{"other"},
	})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(data, &got))
	for _, key := range []string{"name", "label", "measure", "unit", "default", "min", "max", "step", "mates"} {
		assert.Containsf(t, got, key, "Parameter JSON key %q", key)
	}
	assert.Len(t, got, 9)
}

var paramsTestExpected = map[string][]string{
	"smart_pot":         {"liner_base_d", "liner_top_d", "liner_h", "mount_count"},
	"pot_sensor_box":    {"liner_base_d", "liner_top_d", "liner_h"},
	"pot_sensor_lid":    nil,
	"cable_blank":       nil,
	"power_blank":       nil,
	"mux_box":           {"mux_board_l", "mux_board_w", "mux_hole_inset"},
	"mux_lid":           {"mux_board_l", "mux_board_w"},
	"hub_body":          {"mux_board_l", "mux_board_w", "mux_hole_inset"},
	"hub_body_terminal": {"mux_board_l", "mux_board_w", "mux_hole_inset"},
	"hub_lid_mux":       {"mux_board_l", "mux_board_w"},
	"sensor_box":        {"sensor_ix", "sensor_iy", "sensor_ih"},
	"sensor_lid":        {"sensor_ix", "sensor_iy"},
	"perfboard":         {"board_l", "board_w"},
	"carrier_body":      {"board_l", "board_w"},
	"carrier_lid":       {"board_l", "board_w"},
	"feet":              nil,
	"port_blank":        nil,
	"hub_lid_humid":     nil,
}

var paramsTestMates = map[string]map[string][]string{
	"smart_pot": {
		"liner_base_d": {"pot_sensor_box"},
		"liner_top_d":  {"pot_sensor_box"},
		"liner_h":      {"pot_sensor_box"},
		"mount_count":  {},
	},
	"pot_sensor_box": {
		"liner_base_d": {"smart_pot"},
		"liner_top_d":  {"smart_pot"},
		"liner_h":      {"smart_pot"},
	},
	"mux_box": {
		"mux_board_l":    {"mux_lid"},
		"mux_board_w":    {"mux_lid"},
		"mux_hole_inset": {},
	},
	"mux_lid": {
		"mux_board_l": {"mux_box"},
		"mux_board_w": {"mux_box"},
	},
	"hub_body": {
		"mux_board_l":    {"hub_lid_mux"},
		"mux_board_w":    {"hub_lid_mux"},
		"mux_hole_inset": {},
	},
	"hub_body_terminal": {
		"mux_board_l":    {"hub_lid_mux"},
		"mux_board_w":    {"hub_lid_mux"},
		"mux_hole_inset": {},
	},
	"hub_lid_mux": {
		"mux_board_l": {"hub_body", "hub_body_terminal"},
		"mux_board_w": {"hub_body", "hub_body_terminal"},
	},
	"sensor_box": {
		"sensor_ix": {"sensor_lid"},
		"sensor_iy": {"sensor_lid"},
		"sensor_ih": {},
	},
	"sensor_lid": {
		"sensor_ix": {"sensor_box"},
		"sensor_iy": {"sensor_box"},
	},
	"perfboard": {
		"board_l": {"carrier_body", "carrier_lid"},
		"board_w": {"carrier_body", "carrier_lid"},
	},
	"carrier_body": {
		"board_l": {"perfboard", "carrier_lid"},
		"board_w": {"perfboard", "carrier_lid"},
	},
	"carrier_lid": {
		"board_l": {"perfboard", "carrier_body"},
		"board_w": {"perfboard", "carrier_body"},
	},
}

func TestParametersMatchExpectedList(t *testing.T) {
	seen := map[string]bool{}
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			seen[m.ID] = true
			var got []string
			for _, p := range m.Parameters {
				got = append(got, p.Name)
			}
			want, ok := paramsTestExpected[m.ID]
			require.Truef(t, ok, "model %s is missing from the expected parameter table", m.ID)
			assert.Equalf(t, want, got, "model %s parameter list", m.ID)
			if len(want) > 0 {
				assert.Emptyf(t, m.NoParametersNote, "model %s has parameters and must not carry NoParametersNote", m.ID)
			} else {
				assert.NotEmptyf(t, m.NoParametersNote, "model %s offers no parameters and needs NoParametersNote", m.ID)
			}
		}
	}
	for id := range paramsTestExpected {
		assert.Truef(t, seen[id], "catalogue missing model %s", id)
	}
}

func TestEachModelHasParametersOrNoParametersNote(t *testing.T) {
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			hasParams := len(m.Parameters) > 0
			hasNote := strings.TrimSpace(m.NoParametersNote) != ""
			assert.Truef(t, hasParams != hasNote, "model %s must have parameters or NoParametersNote, not both or neither", m.ID)
		}
	}
}

var paramsTestNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func paramsTestOnGrid(t *testing.T, name string, v, min, step float64) {
	t.Helper()
	require.Greaterf(t, step, 0.0, "parameter %s step", name)
	ratio := (v - min) / step
	assert.InDeltaf(t, math.Round(ratio), ratio, 1e-6, "parameter %s value %v is off the %v step grid from %v", name, v, step, min)
}

func TestParametersValidNamesAndBounds(t *testing.T) {
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			for _, p := range m.Parameters {
				assert.Regexpf(t, paramsTestNameRE, p.Name, "model %s parameter name", m.ID)
				assert.NotEmptyf(t, p.Label, "model %s parameter %s Label", m.ID, p.Name)
				assert.NotEmptyf(t, p.Measure, "model %s parameter %s Measure", m.ID, p.Name)
				assert.Containsf(t, []string{"mm", "count"}, p.Unit, "model %s parameter %s Unit", m.ID, p.Name)
				assert.LessOrEqualf(t, p.Min, p.Default, "model %s parameter %s min <= default", m.ID, p.Name)
				assert.LessOrEqualf(t, p.Default, p.Max, "model %s parameter %s default <= max", m.ID, p.Name)
				paramsTestOnGrid(t, p.Name, p.Min, p.Min, p.Step)
				paramsTestOnGrid(t, p.Name, p.Default, p.Min, p.Step)
				paramsTestOnGrid(t, p.Name, p.Max, p.Min, p.Step)
			}
		}
	}
}

var paramsTestRangeRE = regexp.MustCompile(`^\s*([a-z][a-z0-9_]*)\s*=\s*([0-9.]+)\s*;\s*//\s*\[([0-9.]+):([0-9.]+):([0-9.]+)\]`)

type paramsTestScriptDecl struct {
	file                string
	def, min, step, max float64
}

func paramsTestParseScriptDecls(t *testing.T, script string, body []byte) map[string]paramsTestScriptDecl {
	t.Helper()
	out := map[string]paramsTestScriptDecl{}
	for _, line := range strings.Split(string(body), "\n") {
		m := paramsTestRangeRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		vals := make([]float64, 3)
		def, err := strconv.ParseFloat(m[2], 64)
		require.NoErrorf(t, err, "%s: default for %s", script, m[1])
		for i := 0; i < 3; i++ {
			v, err := strconv.ParseFloat(m[3+i], 64)
			require.NoErrorf(t, err, "%s: range for %s", script, m[1])
			vals[i] = v
		}
		_, dup := out[m[1]]
		require.Falsef(t, dup, "%s declares %s twice", script, m[1])
		out[m[1]] = paramsTestScriptDecl{file: script, def: def, min: vals[0], step: vals[1], max: vals[2]}
	}
	return out
}

func TestParameterDefaultsAndRangesMatchPackagedScripts(t *testing.T) {
	scripts := Scripts()
	info, err := fs.Stat(scripts, ".")
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			if len(m.Parameters) == 0 {
				continue
			}
			decls := map[string]paramsTestScriptDecl{}
			paths := append([]string{m.ScriptPath}, m.ScriptDeps...)
			for _, p := range paths {
				body, err := fs.ReadFile(scripts, p)
				require.NoErrorf(t, err, "model %s packaged script %s", m.ID, p)
				for name, d := range paramsTestParseScriptDecls(t, p, body) {
					_, dup := decls[name]
					require.Falsef(t, dup, "model %s closure declares %s more than once", m.ID, name)
					decls[name] = d
				}
			}
			for _, p := range m.Parameters {
				d, ok := decls[p.Name]
				require.Truef(t, ok, "model %s parameter %s is not declared with a // [min:step:max] range in its packaged scripts", m.ID, p.Name)
				assert.InDeltaf(t, d.def, p.Default, 1e-9, "model %s parameter %s default vs %s", m.ID, p.Name, d.file)
				assert.InDeltaf(t, d.min, p.Min, 1e-9, "model %s parameter %s min vs %s", m.ID, p.Name, d.file)
				assert.InDeltaf(t, d.max, p.Max, 1e-9, "model %s parameter %s max vs %s", m.ID, p.Name, d.file)
				assert.InDeltaf(t, d.step, p.Step, 1e-9, "model %s parameter %s step vs %s", m.ID, p.Name, d.file)
			}
		}
	}
}

func paramsTestParameter(t *testing.T, modelID, name string) Parameter {
	t.Helper()
	m, ok := ByID(modelID)
	require.Truef(t, ok, "ByID(%q)", modelID)
	for _, p := range m.Parameters {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("model %s has no parameter %s", modelID, name)
	return Parameter{}
}

func TestParameterMatesAreSymmetricAndShared(t *testing.T) {
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			for _, p := range m.Parameters {
				for _, mateID := range p.Mates {
					assert.NotEqualf(t, m.ID, mateID, "model %s parameter %s mates with itself", m.ID, p.Name)
					mateModel, ok := ByID(mateID)
					require.Truef(t, ok, "model %s parameter %s names unknown mate %s", m.ID, p.Name, mateID)

					var mateParam Parameter
					found := false
					for _, mp := range mateModel.Parameters {
						if mp.Name == p.Name {
							mateParam = mp
							found = true
							break
						}
					}
					require.Truef(t, found, "mate %s of %s does not offer parameter %s", mateID, m.ID, p.Name)
					assert.Containsf(t, mateParam.Mates, m.ID, "mates of %s.%s must be symmetric", mateID, p.Name)
					assert.Equalf(t, p.Label, mateParam.Label, "shared parameter %s label", p.Name)
					assert.Equalf(t, p.Measure, mateParam.Measure, "shared parameter %s measure", p.Name)
					assert.Equalf(t, p.Unit, mateParam.Unit, "shared parameter %s unit", p.Name)
					assert.Equalf(t, p.Default, mateParam.Default, "shared parameter %s default", p.Name)
					assert.Equalf(t, p.Min, mateParam.Min, "shared parameter %s min", p.Name)
					assert.Equalf(t, p.Max, mateParam.Max, "shared parameter %s max", p.Name)
					assert.Equalf(t, p.Step, mateParam.Step, "shared parameter %s step", p.Name)
				}
			}
		}
	}
}

func TestParameterMateGroupsMatchExpected(t *testing.T) {
	for _, enc := range Enclosures() {
		for _, m := range enc.Models {
			wantParams, ok := paramsTestExpected[m.ID]
			require.Truef(t, ok, "model %s missing from expected table", m.ID)
			if len(wantParams) == 0 {
				continue
			}
			wantMates := paramsTestMates[m.ID]
			require.NotNilf(t, wantMates, "model %s missing from expected mates table", m.ID)
			for _, p := range m.Parameters {
				want, ok := wantMates[p.Name]
				require.Truef(t, ok, "model %s parameter %s missing from expected mates table", m.ID, p.Name)
				assert.ElementsMatchf(t, want, p.Mates, "model %s parameter %s mates", m.ID, p.Name)
			}
		}
	}

	// Models with parameters but no mates entry in the table would go unchecked.
	for id, want := range paramsTestExpected {
		if len(want) == 0 {
			continue
		}
		assert.NotNilf(t, paramsTestMates[id], "expected mates table must cover %s", id)
	}
}

func TestParameterNotesCoverFixedPartsAndNoParameterModels(t *testing.T) {
	for _, id := range []string{"feet", "port_blank", "hub_lid_humid", "pot_sensor_lid", "cable_blank", "power_blank"} {
		m, ok := ByID(id)
		require.Truef(t, ok, "ByID(%q)", id)
		assert.Emptyf(t, m.Parameters, "model %s must offer no parameters", id)
		assert.Containsf(t, m.NoParametersNote, "no adjustable sizes", "model %s NoParametersNote must say it has no adjustable sizes", id)
	}

	sensorBox, ok := ByID("pot_sensor_box")
	require.True(t, ok)
	assert.Containsf(t, sensorBox.FixedNote, "mux holder", "pot_sensor_box must state the mux holder is fixed")

	for _, id := range []string{"hub_body", "hub_body_terminal"} {
		m, ok := ByID(id)
		require.Truef(t, ok, "ByID(%q)", id)
		assert.Containsf(t, m.FixedNote, "SHT31-D", "model %s must state the sensor pods are fixed", id)
		assert.Containsf(t, m.FixedNote, "BH1750", "model %s must state the sensor pods are fixed", id)
	}
}

func TestParametersWithoutMatesSerializeAsEmptyList(t *testing.T) {
	p := paramsTestParameter(t, "mux_box", "mux_hole_inset")
	data, err := json.Marshal(p)
	require.NoError(t, err)
	assert.Containsf(t, string(data), `"mates":[]`, "parameter without mates must serialize mates as []")
}
