package tools

import (
	"context"
	"errors"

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

func (t *getAgentTool) call(context.Context, *mcp.CallToolRequest, GetAgentInput) (*mcp.CallToolResult, GetAgentOutput, error) {
	return nil, GetAgentOutput{}, errors.New("get_agent: not implemented")
}
