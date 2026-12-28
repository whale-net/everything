package server

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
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
		Description: "List every non-archived environment in the registry's rank order (read-only). Each entry's `key` is the value the `environment` input of promote, rollback, get_environment_state and get_promotion_history accepts. Paged: pass next_cursor back as cursor while more is true.",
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
// The registry read is unpaged, so the cursor is an offset into it.
func readListEnvironments(ctx context.Context, reg *RegistryClient, in listEnvironmentsIn) (listEnvironmentsOut, error) {
	resp, err := reg.Environment.ListEnvironments(ctx, &pb.ListEnvironmentsRequest{})
	if err != nil {
		return listEnvironmentsOut{}, fmt.Errorf("app-registry-api ListEnvironments: %w", err)
	}
	entries := make([]listEnvironmentsEntry, 0, len(resp.GetEnvironments()))
	for _, e := range resp.GetEnvironments() {
		if e.GetArchived() {
			continue
		}
		entries = append(entries, listEnvironmentsEntry{
			Key:               e.GetKey(),
			DisplayName:       e.GetDisplayName(),
			Rank:              e.GetRank(),
			RequiresApproval:  e.GetRequiresApproval(),
			AllowedPrincipals: append([]string{}, e.GetAllowedPrincipals()...),
		})
	}
	page, err := PaginateSlice(ListEnvironmentsToolName, listEnvironmentsFilters{}, in.Cursor, entries)
	if err != nil {
		return listEnvironmentsOut{}, err
	}
	return listEnvironmentsOut{Environments: page.Items, PageInfo: page.PageInfo}, nil
}

// listEnvironmentsFilters is the (empty) filter set a cursor binds to.
type listEnvironmentsFilters struct{}
