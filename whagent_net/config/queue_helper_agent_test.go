package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRealAgentsYAML_FCMQueueHelper loads the shipped agents.yaml and finds
// the fcm-queue-helper definition.
func TestRealAgentsYAML_FCMQueueHelper(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	var got *AgentDefinitionConfig
	for i := range agents {
		if agents[i].AgentID == "fcm-queue-helper" {
			got = &agents[i]
		}
	}
	require.NotNil(t, got, "agents.yaml must define fcm-queue-helper")
}
