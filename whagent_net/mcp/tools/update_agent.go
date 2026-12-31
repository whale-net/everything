package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// UpdateAgentOutput is update_agent's structured result.
type UpdateAgentOutput struct {
	Current AgentDefinitionOutput `json:"current" jsonschema:"The new current definition"`
}

type updateAgentTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterUpdateAgent registers the update_agent tool on srv.
func RegisterUpdateAgent(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &updateAgentTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_agent",
		Description: "Replace an agent's whole definition (admin only). This is not a patch: any field you omit is cleared or reset (except code_execution and tool_result_offload_mode, which are kept), so read it with get_agent first and send every field. Existing sessions keep the definition they were assigned.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *updateAgentTool) call(ctx context.Context, _ *mcp.CallToolRequest, in AgentDefinitionInput) (*mcp.CallToolResult, UpdateAgentOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, UpdateAgentOutput{}, err
	}
	if _, err := in.ResponseSettings.validatedProto(); err != nil {
		return nil, UpdateAgentOutput{}, err
	}
	resp, err := t.client.UpdateAgent(ctx, in.updateRequest())
	if err != nil {
		return nil, UpdateAgentOutput{}, toolError("UpdateAgent", err)
	}
	return nil, UpdateAgentOutput{Current: agentDefinitionOutput(resp.GetCurrent())}, nil
}
