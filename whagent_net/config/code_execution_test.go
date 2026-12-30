package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func codeExecutionAgentYAML(extra string) []byte {
	return []byte("agents:\n  - agent_id: coder\n    model: test-model\n    tools: none\n" + extra)
}

func TestParse_CodeExecution_NilWhenUnset(t *testing.T) {
	_, agents, err := Parse(codeExecutionAgentYAML(""))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Nil(t, agents[0].CodeExecution)
}

func TestParse_CodeExecution_DecodesTrueAndFalse(t *testing.T) {
	_, agents, err := Parse(codeExecutionAgentYAML("    code_execution: true\n"))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	require.NotNil(t, agents[0].CodeExecution)
	assert.True(t, *agents[0].CodeExecution)

	_, agents, err = Parse(codeExecutionAgentYAML("    code_execution: false\n"))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	require.NotNil(t, agents[0].CodeExecution)
	assert.False(t, *agents[0].CodeExecution)
}

func TestParse_CodeExecution_NonBoolRejected(t *testing.T) {
	for _, v := range []string{"maybe", "1", "\"true\""} {
		_, _, err := Parse(codeExecutionAgentYAML("    code_execution: " + v + "\n"))
		assert.Error(t, err, "code_execution: %s", v)
	}
}
