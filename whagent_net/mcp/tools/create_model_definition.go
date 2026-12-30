package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// CreateModelDefinitionInput is create_model_definition's argument schema.
type CreateModelDefinitionInput struct {
	Name     string `json:"name" jsonschema:"Unused name"`
	Model    string `json:"model" jsonschema:"Model ID sent to the provider"`
	Provider string `json:"provider,omitempty" jsonschema:"JSON object of provider-routing preferences; empty means none"`
}

// CreateModelDefinitionOutput is create_model_definition's structured result.
type CreateModelDefinitionOutput struct {
	ModelDefinition ModelDefinitionOutput `json:"model_definition" jsonschema:"The model definition"`
}

type createModelDefinitionTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterCreateModelDefinition registers the create_model_definition tool on srv.
func RegisterCreateModelDefinition(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &createModelDefinitionTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_model_definition",
		Description: "Create a whagent-net model definition under an unused name (admin only). A name held by any model definition, retired or not, is rejected.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *createModelDefinitionTool) call(ctx context.Context, _ *mcp.CallToolRequest, in CreateModelDefinitionInput) (*mcp.CallToolResult, CreateModelDefinitionOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, CreateModelDefinitionOutput{}, err
	}
	resp, err := t.client.CreateModelDefinition(ctx, &pb.CreateModelDefinitionRequest{Name: in.Name, Model: in.Model, Provider: in.Provider})
	if err != nil {
		return nil, CreateModelDefinitionOutput{}, toolError("CreateModelDefinition", err)
	}
	return nil, CreateModelDefinitionOutput{ModelDefinition: modelDefinitionOutput(resp.GetModelDefinition())}, nil
}
