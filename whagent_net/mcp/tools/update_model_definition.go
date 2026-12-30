package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// UpdateModelDefinitionInput is update_model_definition's argument schema.
type UpdateModelDefinitionInput struct {
	ID       string `json:"id" jsonschema:"The model definition's ID"`
	Model    string `json:"model" jsonschema:"Model ID sent to the provider"`
	Provider string `json:"provider,omitempty" jsonschema:"JSON object of provider-routing preferences; empty clears them"`
}

// UpdateModelDefinitionOutput is update_model_definition's structured result.
type UpdateModelDefinitionOutput struct {
	ModelDefinition ModelDefinitionOutput `json:"model_definition" jsonschema:"The model definition"`
}

type updateModelDefinitionTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterUpdateModelDefinition registers the update_model_definition tool on srv.
func RegisterUpdateModelDefinition(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &updateModelDefinitionTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_model_definition",
		Description: "Replace a model definition's model and provider preferences (admin only). Only a definition that no agent definition, current or historical, references can change. An omitted provider clears the stored preferences.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *updateModelDefinitionTool) call(ctx context.Context, _ *mcp.CallToolRequest, in UpdateModelDefinitionInput) (*mcp.CallToolResult, UpdateModelDefinitionOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, UpdateModelDefinitionOutput{}, err
	}
	resp, err := t.client.UpdateModelDefinition(ctx, &pb.UpdateModelDefinitionRequest{Id: in.ID, Model: in.Model, Provider: in.Provider})
	if err != nil {
		return nil, UpdateModelDefinitionOutput{}, toolError("UpdateModelDefinition", err)
	}
	return nil, UpdateModelDefinitionOutput{ModelDefinition: modelDefinitionOutput(resp.GetModelDefinition())}, nil
}
