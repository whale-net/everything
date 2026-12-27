package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ListAppsToolName lists the registry's apps (images, binaries, firmware).
const ListAppsToolName = "list_apps"

// ListChartsToolName lists the registry's Helm charts.
const ListChartsToolName = "list_charts"

// listCatalogIn is list_apps' and list_charts' shared input.
type listCatalogIn struct {
	Domain          string `json:"domain,omitempty" jsonschema:"only entries in this domain; omit for every domain"`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"also list archived entries; they are hidden by default"`
	Cursor          string `json:"cursor,omitempty" jsonschema:"next_cursor from this tool's previous response, with the same domain and include_archived; omit for the first page"`
}

// catalogEntry is one app or chart.
type catalogEntry struct {
	Domain string `json:"domain"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

type listCatalogOut struct {
	Entries []catalogEntry `json:"entries"`
	PageInfo
}

func registerListApps(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListAppsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List apps (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listCatalogIn) (*mcp.CallToolResult, listCatalogOut, error) {
		return nil, listCatalogOut{}, errors.New("not implemented")
	})
}

func registerListCharts(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListChartsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List charts (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listCatalogIn) (*mcp.CallToolResult, listCatalogOut, error) {
		return nil, listCatalogOut{}, errors.New("not implemented")
	})
}
