package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// GetAgentInput is get_agent's argument schema.
type GetAgentInput struct {
	AgentID        string `json:"agent_id" jsonschema:"The agent's ID"`
	IncludeHistory bool   `json:"include_history,omitempty" jsonschema:"Also return every revision of the definition; requires the agent admin role"`
}

// GetAgentOutput is get_agent's structured result.
type GetAgentOutput struct {
	Current AgentDefinitionOutput   `json:"current" jsonschema:"The current definition; for a retired agent, its last one"`
	History []AgentDefinitionOutput `json:"history,omitempty" jsonschema:"Every revision, oldest first; set only with include_history"`
}

type getAgentTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterGetAgent registers the get_agent tool on srv.
func RegisterGetAgent(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &getAgentTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_agent",
		Description: "Read one whagent-net agent definition by ID. include_history, and reading a retired agent, require the agent admin role.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *getAgentTool) call(ctx context.Context, _ *mcp.CallToolRequest, in GetAgentInput) (*mcp.CallToolResult, GetAgentOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, GetAgentOutput{}, err
	}
	resp, err := t.client.GetAgent(ctx, &pb.GetAgentRequest{AgentId: in.AgentID, IncludeHistory: in.IncludeHistory})
	if err != nil {
		return nil, GetAgentOutput{}, toolError("GetAgent", err)
	}
	out := GetAgentOutput{Current: agentDefinitionOutput(resp.GetCurrent())}
	for _, d := range resp.GetHistory() {
		out.History = append(out.History, agentDefinitionOutput(d))
	}
	return nil, out, nil
}
