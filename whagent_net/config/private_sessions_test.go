package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func privateSessionsAgentYAML(extra string) []byte {
	return []byte("agents:\n  - agent_id: coder\n    model: test-model\n    tools: none\n" + extra)
}

func TestParse_PrivateSessions_DefaultsFalseAndDecodesBool(t *testing.T) {
	_, agents, err := Parse(privateSessionsAgentYAML(""))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.False(t, agents[0].PrivateSessions, "private_sessions must default off")

	_, agents, err = Parse(privateSessionsAgentYAML("    private_sessions: true\n"))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.True(t, agents[0].PrivateSessions)

	_, agents, err = Parse(privateSessionsAgentYAML("    private_sessions: false\n"))
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.False(t, agents[0].PrivateSessions)
}

func TestParse_PrivateSessions_NonBoolRejected(t *testing.T) {
	for _, v := range []string{"maybe", "1", `"true"`} {
		_, _, err := Parse(privateSessionsAgentYAML("    private_sessions: " + v + "\n"))
		assert.Error(t, err, "private_sessions: %s", v)
	}
}
