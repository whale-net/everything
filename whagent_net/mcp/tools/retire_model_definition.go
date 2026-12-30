package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// RetireModelDefinitionInput is retire_model_definition's argument schema.
type RetireModelDefinitionInput struct {
	ID string `json:"id" jsonschema:"The model definition's ID"`
}

// RetireModelDefinitionOutput is retire_model_definition's structured result.
type RetireModelDefinitionOutput struct {
	ModelDefinition ModelDefinitionOutput `json:"model_definition" jsonschema:"The model definition"`
}

type retireModelDefinitionTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterRetireModelDefinition registers the retire_model_definition tool on srv.
func RegisterRetireModelDefinition(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &retireModelDefinitionTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "retire_model_definition",
		Description: "Retire a model definition (admin only). Retirement is permanent: its name can never be reused and no agent can be created or updated to use it. Rejected while a current agent references it.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *retireModelDefinitionTool) call(ctx context.Context, _ *mcp.CallToolRequest, in RetireModelDefinitionInput) (*mcp.CallToolResult, RetireModelDefinitionOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, RetireModelDefinitionOutput{}, err
	}
	resp, err := t.client.RetireModelDefinition(ctx, &pb.RetireModelDefinitionRequest{Id: in.ID})
	if err != nil {
		return nil, RetireModelDefinitionOutput{}, toolError("RetireModelDefinition", err)
	}
	return nil, RetireModelDefinitionOutput{ModelDefinition: modelDefinitionOutput(resp.GetModelDefinition())}, nil
}
