// Package releasescope resolves a release selection (a scope string or the
// release-trigger picker's checkbox tokens) into the ReleaseTargetInput list
// TriggerRelease expects. The UI and the MCP server share it so both release
// exactly the same targets for the same selection.
package releasescope

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/grpc"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// DemoDomain is the one domain the "all" scope excludes by default, matching
// release.yml's include_demo workflow_dispatch input. An explicit domain-name
// or list entry naming "demo" is never filtered.
const DemoDomain = "demo"

// Picker token kind prefixes the release-trigger picker's checkboxes use:
// "domain:<name>" | "app:<full_name>" | "chart:<full_name>". The UI's
// pages.PickerToken builds these strings; ResolveSelections parses them.
const (
	PickerKindDomain = "domain"
	PickerKindApp    = "app"
	PickerKindChart  = "chart"
)

// CatalogClient is the narrow registry surface scope resolution reads from;
// pb.AppRegistryClient satisfies it.
type CatalogClient interface {
	ListApps(ctx context.Context, in *pb.ListAppsRequest, opts ...grpc.CallOption) (*pb.ListAppsResponse, error)
	ListCharts(ctx context.Context, in *pb.ListChartsRequest, opts ...grpc.CallOption) (*pb.ListChartsResponse, error)
}

// TargetKindFromApp mirrors tools/release_helper_go/cmd/metadata.go's
// determineArtifactKind (cli/binary -> BINARY, firmware -> FIRMWARE,
// default -> IMAGE). Duplicated rather than imported: release_helper_go/cmd
// pulls in cobra and Bazel-checkout-dependent helpers that make no sense in
// a deployed container (same precedent as ui/matrix's isBinaryTool). Keep
// both in sync if AppType grows a new value.
func TargetKindFromApp(app *pb.App) pb.ArtifactKind {
	switch app.GetAppType() {
	case "cli", "binary":
		return pb.ArtifactKind_ARTIFACT_KIND_BINARY
	case "firmware":
		return pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE
	default:
		return pb.ArtifactKind_ARTIFACT_KIND_IMAGE
	}
}

// Catalog is the releasable universe a selection resolves against: every
// ACTIVE app and chart (never MISSING/ARCHIVED). It includes cli/binary
// apps -- see targetsFromAppsAndCharts for why they release as IMAGE-kind
// targets despite TargetKindFromApp reporting BINARY for them.
type Catalog struct {
	Apps   []*pb.App
	Charts []*pb.Chart
}

// FetchCatalog lists the registry's ACTIVE apps and charts with one
// unfiltered ListApps + ListCharts, filtering status client-side.
func FetchCatalog(ctx context.Context, client CatalogClient) (*Catalog, error) {
	appsResp, err := client.ListApps(ctx, &pb.ListAppsRequest{})
	if err != nil {
		return nil, fmt.Errorf("ListApps: %w", err)
	}
	chartsResp, err := client.ListCharts(ctx, &pb.ListChartsRequest{})
	if err != nil {
		return nil, fmt.Errorf("ListCharts: %w", err)
	}

	cat := &Catalog{}
	for _, a := range appsResp.GetApps() {
		if a.GetStatus() == pb.AppStatus_APP_STATUS_ACTIVE {
			cat.Apps = append(cat.Apps, a)
		}
	}
	for _, c := range chartsResp.GetCharts() {
		if c.GetStatus() == pb.AppStatus_APP_STATUS_ACTIVE {
			cat.Charts = append(cat.Charts, c)
		}
	}
	return cat, nil
}

func filterAppsExcludingDomain(apps []*pb.App, domain string) []*pb.App {
	out := make([]*pb.App, 0, len(apps))
	for _, a := range apps {
		if a.GetDomain() != domain {
			out = append(out, a)
		}
	}
	return out
}

func filterChartsExcludingDomain(charts []*pb.Chart, domain string) []*pb.Chart {
	out := make([]*pb.Chart, 0, len(charts))
	for _, c := range charts {
		if c.GetDomain() != domain {
			out = append(out, c)
		}
	}
	return out
}

// targetsFromAppsAndCharts builds the ReleaseTargetInput list TriggerRelease
// expects, sorted by owner full name so resolution is deterministic.
//
// Every app target's Kind is ARTIFACT_KIND_IMAGE regardless of AppType (not
// TargetKindFromApp's mapping). At the TriggerRelease level IMAGE vs CHART
// only distinguishes app from chart targets; TriggerRelease rejects BINARY,
// normalizes firmware apps to FIRMWARE server-side, and the worker routes
// cli apps to an S3 binary publish by AppType (worker/release/plan.go,
// finalize.go).
func targetsFromAppsAndCharts(apps []*pb.App, charts []*pb.Chart) []*pb.ReleaseTargetInput {
	targets := make([]*pb.ReleaseTargetInput, 0, len(apps)+len(charts))
	for _, a := range apps {
		targets = append(targets, &pb.ReleaseTargetInput{
			OwnerFullName: a.GetFullName(),
			Kind:          pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		})
	}
	for _, c := range charts {
		targets = append(targets, &pb.ReleaseTargetInput{
			OwnerFullName: c.GetFullName(),
			Kind:          pb.ArtifactKind_ARTIFACT_KIND_CHART,
		})
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].GetOwnerFullName() < targets[j].GetOwnerFullName()
	})
	return targets
}

// ResolveScope expands rawScope -- "all", a single domain name, or a
// comma-separated list of app/chart names (full name, short name, or a
// domain name as one entry) -- into release targets, following the grammar
// of release.yml's apps/helm_charts inputs unified across apps and charts.
// includeDemo mirrors release.yml's include_demo input: only "all" is
// demo-filtered by default.
func ResolveScope(ctx context.Context, client CatalogClient, rawScope string, includeDemo bool) ([]*pb.ReleaseTargetInput, error) {
	scope := strings.TrimSpace(rawScope)
	if scope == "" {
		return nil, fmt.Errorf(`scope is required ("all", a domain name, or a comma-separated app/chart list)`)
	}

	cat, err := FetchCatalog(ctx, client)
	if err != nil {
		return nil, err
	}

	if strings.EqualFold(scope, "all") {
		apps, charts := cat.Apps, cat.Charts
		if !includeDemo {
			apps = filterAppsExcludingDomain(apps, DemoDomain)
			charts = filterChartsExcludingDomain(charts, DemoDomain)
		}
		if len(apps) == 0 && len(charts) == 0 {
			return nil, fmt.Errorf(`scope "all" resolved to no releasable apps or charts`)
		}
		return targetsFromAppsAndCharts(apps, charts), nil
	}

	return resolveScopeTokens(scope, cat)
}

// resolveScopeTokens resolves a comma-separated scope string against cat.
// Each token is tried, in order, as an exact full name, a domain name, then
// a short name that must be unique across apps and charts combined. Every
// unknown or ambiguous token is reported together in one error.
func resolveScopeTokens(scope string, cat *Catalog) ([]*pb.ReleaseTargetInput, error) {
	byFullApp := make(map[string]*pb.App, len(cat.Apps))
	byNameApp := make(map[string][]*pb.App, len(cat.Apps))
	byDomainApp := make(map[string][]*pb.App, len(cat.Apps))
	for _, a := range cat.Apps {
		byFullApp[a.GetFullName()] = a
		byNameApp[a.GetName()] = append(byNameApp[a.GetName()], a)
		byDomainApp[a.GetDomain()] = append(byDomainApp[a.GetDomain()], a)
	}

	byFullChart := make(map[string]*pb.Chart, len(cat.Charts))
	byNameChart := make(map[string][]*pb.Chart, len(cat.Charts))
	byDomainChart := make(map[string][]*pb.Chart, len(cat.Charts))
	for _, c := range cat.Charts {
		byFullChart[c.GetFullName()] = c
		byNameChart[c.GetName()] = append(byNameChart[c.GetName()], c)
		byDomainChart[c.GetDomain()] = append(byDomainChart[c.GetDomain()], c)
	}

	var resultApps []*pb.App
	var resultCharts []*pb.Chart
	seenApp := map[string]bool{}
	seenChart := map[string]bool{}
	var invalid []string

	addApp := func(a *pb.App) {
		if !seenApp[a.GetFullName()] {
			seenApp[a.GetFullName()] = true
			resultApps = append(resultApps, a)
		}
	}
	addChart := func(c *pb.Chart) {
		if !seenChart[c.GetFullName()] {
			seenChart[c.GetFullName()] = true
			resultCharts = append(resultCharts, c)
		}
	}

	for _, raw := range strings.Split(scope, ",") {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}

		app, appOK := byFullApp[token]
		chart, chartOK := byFullChart[token]
		if appOK && chartOK {
			invalid = append(invalid, fmt.Sprintf("%s (ambiguous: matches both app %s and chart %s)", token, app.GetFullName(), chart.GetFullName()))
			continue
		}
		if appOK {
			addApp(app)
			continue
		}
		if chartOK {
			addChart(chart)
			continue
		}

		domainApps, hasDomainApps := byDomainApp[token]
		domainCharts, hasDomainCharts := byDomainChart[token]
		if hasDomainApps || hasDomainCharts {
			for _, a := range domainApps {
				addApp(a)
			}
			for _, c := range domainCharts {
				addChart(c)
			}
			continue
		}

		nameApps := byNameApp[token]
		nameCharts := byNameChart[token]
		switch total := len(nameApps) + len(nameCharts); {
		case total == 1 && len(nameApps) == 1:
			addApp(nameApps[0])
		case total == 1 && len(nameCharts) == 1:
			addChart(nameCharts[0])
		case total > 1:
			names := make([]string, 0, total)
			for _, a := range nameApps {
				names = append(names, a.GetFullName()+" (app)")
			}
			for _, c := range nameCharts {
				names = append(names, c.GetFullName()+" (chart)")
			}
			invalid = append(invalid, fmt.Sprintf("%s (ambiguous: %s)", token, strings.Join(names, ", ")))
		default:
			invalid = append(invalid, token)
		}
	}

	if len(invalid) > 0 {
		return nil, fmt.Errorf("invalid or ambiguous scope entries: %s", strings.Join(invalid, "; "))
	}
	if len(resultApps) == 0 && len(resultCharts) == 0 {
		return nil, fmt.Errorf("scope %q resolved to no releasable apps or charts", scope)
	}
	return targetsFromAppsAndCharts(resultApps, resultCharts), nil
}

// ResolveSelections expands picker tokens ("domain:<name>",
// "app:<full_name>", "chart:<full_name>") into release targets. Tokens are
// already disambiguated, so no short-name resolution applies.
func ResolveSelections(ctx context.Context, client CatalogClient, selections []string) ([]*pb.ReleaseTargetInput, error) {
	if len(selections) == 0 {
		return nil, fmt.Errorf("select at least one domain, app, or chart to release")
	}

	cat, err := FetchCatalog(ctx, client)
	if err != nil {
		return nil, err
	}

	byFullApp := make(map[string]*pb.App, len(cat.Apps))
	byDomainApp := make(map[string][]*pb.App, len(cat.Apps))
	for _, a := range cat.Apps {
		byFullApp[a.GetFullName()] = a
		byDomainApp[a.GetDomain()] = append(byDomainApp[a.GetDomain()], a)
	}
	byFullChart := make(map[string]*pb.Chart, len(cat.Charts))
	byDomainChart := make(map[string][]*pb.Chart, len(cat.Charts))
	for _, c := range cat.Charts {
		byFullChart[c.GetFullName()] = c
		byDomainChart[c.GetDomain()] = append(byDomainChart[c.GetDomain()], c)
	}

	var resultApps []*pb.App
	var resultCharts []*pb.Chart
	seenApp := map[string]bool{}
	seenChart := map[string]bool{}
	addApp := func(a *pb.App) {
		if !seenApp[a.GetFullName()] {
			seenApp[a.GetFullName()] = true
			resultApps = append(resultApps, a)
		}
	}
	addChart := func(c *pb.Chart) {
		if !seenChart[c.GetFullName()] {
			seenChart[c.GetFullName()] = true
			resultCharts = append(resultCharts, c)
		}
	}

	var invalid []string
	for _, token := range selections {
		kind, value, ok := strings.Cut(token, ":")
		if !ok {
			invalid = append(invalid, token)
			continue
		}
		switch kind {
		case PickerKindDomain:
			apps, hasApps := byDomainApp[value]
			charts, hasCharts := byDomainChart[value]
			if !hasApps && !hasCharts {
				invalid = append(invalid, fmt.Sprintf("domain %q has no releasable apps or charts", value))
				continue
			}
			for _, a := range apps {
				addApp(a)
			}
			for _, c := range charts {
				addChart(c)
			}
		case PickerKindApp:
			a, ok := byFullApp[value]
			if !ok {
				invalid = append(invalid, fmt.Sprintf("app %q not found", value))
				continue
			}
			addApp(a)
		case PickerKindChart:
			c, ok := byFullChart[value]
			if !ok {
				invalid = append(invalid, fmt.Sprintf("chart %q not found", value))
				continue
			}
			addChart(c)
		default:
			invalid = append(invalid, token)
		}
	}

	if len(invalid) > 0 {
		return nil, fmt.Errorf("invalid selection: %s", strings.Join(invalid, "; "))
	}
	if len(resultApps) == 0 && len(resultCharts) == 0 {
		return nil, fmt.Errorf("selection resolved to no releasable apps or charts")
	}
	return targetsFromAppsAndCharts(resultApps, resultCharts), nil
}
