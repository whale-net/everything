package tools

import (
	"context"
	"errors"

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
		Description: "Replace an agent's whole definition (admin only). This is not a patch: any field you omit is cleared or reset, so read it with get_agent first and send every field. Existing sessions keep the definition they were assigned.",
	}, t.call)
}

func (t *updateAgentTool) call(context.Context, *mcp.CallToolRequest, AgentDefinitionInput) (*mcp.CallToolResult, UpdateAgentOutput, error) {
	return nil, UpdateAgentOutput{}, errors.New("update_agent: not implemented")
}
