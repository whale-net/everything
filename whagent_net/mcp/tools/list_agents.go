package tools

import (
	"context"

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

// call forwards to api, which alone validates the request and checks roles.
func (t *listAgentsTool) call(ctx context.Context, _ *mcp.CallToolRequest, in ListAgentsInput) (*mcp.CallToolResult, ListAgentsOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, ListAgentsOutput{}, err
	}
	resp, err := t.client.ListAgents(ctx, &pb.ListAgentsRequest{IncludeRetired: in.IncludeRetired})
	if err != nil {
		return nil, ListAgentsOutput{}, toolError("ListAgents", err)
	}
	out := ListAgentsOutput{Agents: make([]AgentDefinitionOutput, 0, len(resp.GetAgents()))}
	for _, d := range resp.GetAgents() {
		out.Agents = append(out.Agents, agentDefinitionOutput(d))
	}
	return nil, out, nil
}
