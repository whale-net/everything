package tools

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// ListAgentsInput is list_agents' argument schema.
type ListAgentsInput struct {
	IncludeRetired bool `json:"include_retired,omitempty" jsonschema:"Also return retired agents; requires the agent admin role"`
}

// ListAgentsOutput is list_agents' structured result.
type ListAgentsOutput struct {
	Agents []AgentDefinitionOutput `json:"agents" jsonschema:"Current agent definitions, ordered by agent_id"`
}

type listAgentsTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterListAgents registers the list_agents tool on srv.
func RegisterListAgents(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &listAgentsTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_agents",
		Description: "List whagent-net agent definitions with every field update_agent can set. include_retired also returns retired agents and requires the agent admin role.",
	}, t.call)
}

func (t *listAgentsTool) call(context.Context, *mcp.CallToolRequest, ListAgentsInput) (*mcp.CallToolResult, ListAgentsOutput, error) {
	return nil, ListAgentsOutput{}, errors.New("list_agents: not implemented")
}
