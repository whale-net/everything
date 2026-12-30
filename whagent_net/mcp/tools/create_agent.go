package tools

import (
	"context"
	"errors"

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

func (t *createAgentTool) call(context.Context, *mcp.CallToolRequest, AgentDefinitionInput) (*mcp.CallToolResult, CreateAgentOutput, error) {
	return nil, CreateAgentOutput{}, errors.New("create_agent: not implemented")
}
