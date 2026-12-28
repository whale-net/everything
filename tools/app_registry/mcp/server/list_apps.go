package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/releasescope"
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

// listCatalogFilters is what a list_apps / list_charts cursor binds to.
type listCatalogFilters struct {
	Domain          string `json:"domain"`
	IncludeArchived bool   `json:"include_archived"`
}

// catalogEntry is one app or chart. Kind uses rollback's spelling.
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

const listCatalogNameUse = "Each entry's `name` is what trigger_release's apps/charts, rollback's owner_full_name (with `kind` as rollback's kind), get_environment_state's name and get_promotion_history's name accept."

func registerListApps(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListAppsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List the registry's apps for a domain, or every domain when domain is omitted (read-only). " +
			"Firmware apps are listed with kind firmware alongside image and binary apps; archived apps are hidden unless include_archived. " +
			listCatalogNameUse + " A firmware app's `name` is what list_firmware_builds accepts. " +
			"Paged: when more is true, call again with next_cursor.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listCatalogIn) (*mcp.CallToolResult, listCatalogOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, listCatalogOut{}, err
		}
		statuses := listCatalogStatuses(in.IncludeArchived)
		page, err := PaginateRegistry(callCtx, ListAppsToolName, listCatalogFilters{in.Domain, in.IncludeArchived}, in.Cursor,
			func(ctx context.Context, token string, size int32) ([]*pb.App, string, error) {
				resp, err := reg.App.ListApps(ctx, &pb.ListAppsRequest{Domain: in.Domain, Statuses: statuses,
					Page: &pb.PageRequest{PageSize: size, PageToken: token}})
				if err != nil {
					return nil, "", fmt.Errorf("app-registry-api ListApps: %w", err)
				}
				return resp.GetApps(), resp.GetPage().GetNextPageToken(), nil
			})
		if err != nil {
			return nil, listCatalogOut{}, err
		}
		out := listCatalogOut{Entries: make([]catalogEntry, 0, len(page.Items)), PageInfo: page.PageInfo}
		for _, a := range page.Items {
			out.Entries = append(out.Entries, catalogEntry{Domain: a.GetDomain(), Name: a.GetFullName(),
				Kind: kindName(releasescope.TargetKindFromApp(a)), Status: appStatusName(a.GetStatus())})
		}
		if err := checkEmptyListDomain(callCtx, reg, in, len(out.Entries)); err != nil {
			return nil, listCatalogOut{}, err
		}
		return nil, out, nil
	})
}

func registerListCharts(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        ListChartsToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List the registry's Helm charts for a domain, or every domain when domain is omitted (read-only). " +
			"Every entry has kind chart; archived charts are hidden unless include_archived. " +
			listCatalogNameUse + " Paged: when more is true, call again with next_cursor.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listCatalogIn) (*mcp.CallToolResult, listCatalogOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, listCatalogOut{}, err
		}
		statuses := listCatalogStatuses(in.IncludeArchived)
		page, err := PaginateRegistry(callCtx, ListChartsToolName, listCatalogFilters{in.Domain, in.IncludeArchived}, in.Cursor,
			func(ctx context.Context, token string, size int32) ([]*pb.Chart, string, error) {
				resp, err := reg.App.ListCharts(ctx, &pb.ListChartsRequest{Domain: in.Domain, Statuses: statuses,
					Page: &pb.PageRequest{PageSize: size, PageToken: token}})
				if err != nil {
					return nil, "", fmt.Errorf("app-registry-api ListCharts: %w", err)
				}
				return resp.GetCharts(), resp.GetPage().GetNextPageToken(), nil
			})
		if err != nil {
			return nil, listCatalogOut{}, err
		}
		out := listCatalogOut{Entries: make([]catalogEntry, 0, len(page.Items)), PageInfo: page.PageInfo}
		for _, c := range page.Items {
			out.Entries = append(out.Entries, catalogEntry{Domain: c.GetDomain(), Name: c.GetFullName(),
				Kind: "chart", Status: appStatusName(c.GetStatus())})
		}
		if err := checkEmptyListDomain(callCtx, reg, in, len(out.Entries)); err != nil {
			return nil, listCatalogOut{}, err
		}
		return nil, out, nil
	})
}

// listCatalogStatuses is the registry's default [ACTIVE, MISSING], plus
// ARCHIVED when asked for.
func listCatalogStatuses(includeArchived bool) []pb.AppStatus {
	st := []pb.AppStatus{pb.AppStatus_APP_STATUS_ACTIVE, pb.AppStatus_APP_STATUS_MISSING}
	if includeArchived {
		st = append(st, pb.AppStatus_APP_STATUS_ARCHIVED)
	}
	return st
}

// checkEmptyListDomain turns an empty first page for a named domain into
// ResolveDomain's error when that domain is unknown; any entry proves it exists.
func checkEmptyListDomain(ctx context.Context, reg *RegistryClient, in listCatalogIn, n int) error {
	if n > 0 || in.Domain == "" || in.Cursor != "" {
		return nil
	}
	return ResolveDomain(ctx, reg, in.Domain)
}

// appStatusName is a status's lowercase name, e.g. "active".
func appStatusName(st pb.AppStatus) string {
	return strings.ToLower(strings.TrimPrefix(st.String(), "APP_STATUS_"))
}
