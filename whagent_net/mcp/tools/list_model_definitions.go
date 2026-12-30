package tools

import (
	"context"
	"errors"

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

func (t *listModelDefinitionsTool) call(context.Context, *mcp.CallToolRequest, ListModelDefinitionsInput) (*mcp.CallToolResult, ListModelDefinitionsOutput, error) {
	return nil, ListModelDefinitionsOutput{}, errors.New("list_model_definitions: not implemented")
}
