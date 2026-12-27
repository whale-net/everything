package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ListEnvironmentsToolName lists every non-archived environment in rank order.
const ListEnvironmentsToolName = "list_environments"

type listEnvironmentsIn struct {
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous list_environments response; omit for the first page"`
}

// listEnvironmentsEntry is one environment; Key is what every
// environment-scoped tool's environment input accepts.
type listEnvironmentsEntry struct {
	Key               string   `json:"key"`
	DisplayName       string   `json:"display_name"`
	Rank              int32    `json:"rank"`
	RequiresApproval  bool     `json:"requires_approval"`
	AllowedPrincipals []string `json:"allowed_principals"`
}

type listEnvironmentsOut struct {
	Environments []listEnvironmentsEntry `json:"environments"`
	PageInfo
}

func registerListEnvironments(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListEnvironmentsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List every non-archived environment in rank order (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listEnvironmentsIn) (*mcp.CallToolResult, listEnvironmentsOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, listEnvironmentsOut{}, err
		}
		out, err := readListEnvironments(callCtx, reg, in)
		return nil, out, err
	})
}

// readListEnvironments serves one page of list_environments as the caller.
func readListEnvironments(ctx context.Context, reg *RegistryClient, in listEnvironmentsIn) (listEnvironmentsOut, error) {
	return listEnvironmentsOut{}, errors.New("list_environments: not implemented")
}
