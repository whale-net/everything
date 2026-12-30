package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// GetModelDefinitionInput is get_model_definition's argument schema.
type GetModelDefinitionInput struct {
	ID string `json:"id" jsonschema:"The model definition's ID"`
}

// GetModelDefinitionOutput is get_model_definition's structured result.
type GetModelDefinitionOutput struct {
	ModelDefinition ModelDefinitionOutput `json:"model_definition" jsonschema:"The model definition"`
}

type getModelDefinitionTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterGetModelDefinition registers the get_model_definition tool on srv.
func RegisterGetModelDefinition(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &getModelDefinitionTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_model_definition",
		Description: "Read one whagent-net model definition by ID. Reading a retired one requires the agent admin role.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *getModelDefinitionTool) call(ctx context.Context, _ *mcp.CallToolRequest, in GetModelDefinitionInput) (*mcp.CallToolResult, GetModelDefinitionOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, GetModelDefinitionOutput{}, err
	}
	resp, err := t.client.GetModelDefinition(ctx, &pb.GetModelDefinitionRequest{Id: in.ID})
	if err != nil {
		return nil, GetModelDefinitionOutput{}, toolError("GetModelDefinition", err)
	}
	return nil, GetModelDefinitionOutput{ModelDefinition: modelDefinitionOutput(resp.GetModelDefinition())}, nil
}
