package tools

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunPythonDefinition_SchemaAndStability(t *testing.T) {
	d1 := RunPythonDefinition()
	d2 := RunPythonDefinition()

	assert.Equal(t, RunPythonName, d1.Name)
	assert.Equal(t, "run_python", d1.Name)
	assert.NotEmpty(t, d1.Description)
	assert.Contains(t, d1.Description, "pathlib.Path")
	assert.Contains(t, d1.Description, "open()")
	assert.Contains(t, d1.Description, "bytearray", "description must warn about the Monty dialect subset")
	for _, doc := range []string{
		"list_tools()",
		"describe_tool(name)",
		"call_tool(name, args)",
	} {
		assert.Contains(t, d1.Description, doc, "run_python description must document %s", doc)
	}

	b1, err := json.Marshal(d1)
	require.NoError(t, err)
	b2, err := json.Marshal(d2)
	require.NoError(t, err)
	assert.Equal(t, string(b1), string(b2), "definition must be byte-identical across calls")

	props, ok := d1.Parameters["properties"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, props, "code")
	assert.Contains(t, props, "input_artifact_ids")
	assert.Contains(t, props, "input_context_ids")
	assert.Equal(t, []string{"code"}, d1.Parameters["required"])
	// Inputs are references only: no raw payload argument is ever offered.
	assert.Len(t, props, 3, "run_python exposes only code plus compact id lists")
}
