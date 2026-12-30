package tools

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// RetireAgentInput is retire_agent's argument schema.
type RetireAgentInput struct {
	AgentID string `json:"agent_id" jsonschema:"The agent's ID"`
}

// RetireAgentOutput is retire_agent's structured result.
type RetireAgentOutput struct {
	Definition AgentDefinitionOutput `json:"definition" jsonschema:"The closed definition"`
}

type retireAgentTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterRetireAgent registers the retire_agent tool on srv.
func RegisterRetireAgent(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &retireAgentTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "retire_agent",
		Description: "Retire an agent definition (admin only). Retirement is permanent: the agent_id can never be reused and no new session can be started with it. Existing sessions keep running and history stays readable.",
	}, t.call)
}

func (t *retireAgentTool) call(context.Context, *mcp.CallToolRequest, RetireAgentInput) (*mcp.CallToolResult, RetireAgentOutput, error) {
	return nil, RetireAgentOutput{}, errors.New("retire_agent: not implemented")
}
