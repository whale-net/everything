package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// ListModelDefinitionsInput is list_model_definitions's argument schema.
type ListModelDefinitionsInput struct {
	IncludeRetired bool `json:"include_retired,omitempty" jsonschema:"Also return retired model definitions; ignored without the agent admin role"`
}

// ListModelDefinitionsOutput is list_model_definitions's structured result.
type ListModelDefinitionsOutput struct {
	ModelDefinitions []ModelDefinitionOutput `json:"model_definitions" jsonschema:"Model definitions"`
}

type listModelDefinitionsTool struct {
	client pb.SessionServiceClient
	grant  GrantSource
}

// RegisterListModelDefinitions registers the list_model_definitions tool on srv.
func RegisterListModelDefinitions(srv *mcp.Server, client pb.SessionServiceClient, grant GrantSource) {
	t := &listModelDefinitionsTool{client: client, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_model_definitions",
		Description: "List whagent-net model definitions. include_retired also returns retired ones for the agent admin role and is ignored otherwise.",
	}, t.call)
}

// call forwards to api, which alone validates the request and checks roles.
func (t *listModelDefinitionsTool) call(ctx context.Context, _ *mcp.CallToolRequest, in ListModelDefinitionsInput) (*mcp.CallToolResult, ListModelDefinitionsOutput, error) {
	ctx, err := resolveFrameworkGrantToken(ctx, t.grant)
	if err != nil {
		return nil, ListModelDefinitionsOutput{}, err
	}
	resp, err := t.client.ListModelDefinitions(ctx, &pb.ListModelDefinitionsRequest{IncludeRetired: in.IncludeRetired})
	if err != nil {
		return nil, ListModelDefinitionsOutput{}, toolError("ListModelDefinitions", err)
	}
	out := ListModelDefinitionsOutput{ModelDefinitions: make([]ModelDefinitionOutput, 0, len(resp.GetModelDefinitions()))}
	for _, d := range resp.GetModelDefinitions() {
		out.ModelDefinitions = append(out.ModelDefinitions, modelDefinitionOutput(d))
	}
	return nil, out, nil
}
