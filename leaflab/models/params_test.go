package models

import (
	"encoding/json"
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
