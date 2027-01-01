package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// TestAgentTools_PrivateSessionsRoundTrip covers the private_sessions opt-in
// across the MCP agent tools: create_agent and update_agent must forward an
// explicitly supplied private_sessions without dropping it, and the rendered
// definition must expose it so an admin can read and edit the flag.
func TestAgentTools_PrivateSessionsRoundTrip(t *testing.T) {
	for _, toolName := range []string{"create_agent", "update_agent"} {
		t.Run(toolName, func(t *testing.T) {
			var gotPrivate *bool
			client := &fakeSessionServiceClient{
				createAgentFunc: func(_ context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
					gotPrivate = in.PrivateSessions
					return &pb.CreateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a", PrivateSessions: true}}, nil
				},
				updateAgentFunc: func(_ context.Context, in *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
					gotPrivate = in.PrivateSessions
					return &pb.UpdateAgentResponse{Current: &pb.AgentDefinition{AgentId: "agent-a", PrivateSessions: true}}, nil
				},
			}

			args := agentToolArgs()
			args["private_sessions"] = true
			res := callAgentTool(t, client, toolName, args)
			require.False(t, res.IsError, "%+v", res.Content)

			require.NotNil(t, gotPrivate, "private_sessions must be forwarded to the API request")
			assert.True(t, *gotPrivate)

			raw, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			var doc map[string]any
			require.NoError(t, json.Unmarshal(raw, &doc))
			current, ok := doc["current"].(map[string]any)
			require.True(t, ok, "structured result must carry current: %s", raw)
			assert.Equal(t, true, current["private_sessions"], "the rendered definition must expose private_sessions")
		})
	}
}
