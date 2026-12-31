package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// CreateAgentOutput is create_agent's structured result.
type CreateAgentOutput struct {
	Current AgentDefinitionOutput `json:"current" jsonschema:"The created definition"`
}

type createAgentTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterCreateAgent registers the create_agent tool on srv.
func RegisterCreateAgent(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &createAgentTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_agent",
		Description: "Create a whagent-net agent definition under an unused agent_id (admin only). An ID held by any agent, retired or not, is rejected.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *createAgentTool) call(ctx context.Context, _ *mcp.CallToolRequest, in AgentDefinitionInput) (*mcp.CallToolResult, CreateAgentOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, CreateAgentOutput{}, err
	}
	if _, err := in.ResponseSettings.validatedProto(); err != nil {
		return nil, CreateAgentOutput{}, err
	}
	resp, err := t.client.CreateAgent(ctx, in.createRequest())
	if err != nil {
		return nil, CreateAgentOutput{}, toolError("CreateAgent", err)
	}
	return nil, CreateAgentOutput{Current: agentDefinitionOutput(resp.GetCurrent())}, nil
}
