// Package releasescope resolves a release selection (a scope string or the
// release-trigger picker's checkbox tokens) into the ReleaseTargetInput list
// TriggerRelease expects. The UI and the MCP server share it so both release
// exactly the same targets for the same selection.
package releasescope

import (
	"context"
	"errors"

	"google.golang.org/grpc"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

var errNotImplemented = errors.New("releasescope: not implemented")

// DemoDomain is the domain the "all" scope excludes unless includeDemo is set.
const DemoDomain = "demo"

// Picker token kind prefixes: "domain:<name>" | "app:<full_name>" | "chart:<full_name>".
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

// Catalog is the releasable universe: every ACTIVE app and chart.
type Catalog struct {
	Apps   []*pb.App
	Charts []*pb.Chart
}

// FetchCatalog lists the registry's ACTIVE apps and charts.
func FetchCatalog(ctx context.Context, client CatalogClient) (*Catalog, error) {
	return nil, errNotImplemented
}

// TargetKindFromApp reports the build-artifact kind an app produces.
func TargetKindFromApp(app *pb.App) pb.ArtifactKind {
	return pb.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED
}

// ResolveScope expands "all", a domain name, or a comma-separated app/chart
// list into release targets.
func ResolveScope(ctx context.Context, client CatalogClient, rawScope string, includeDemo bool) ([]*pb.ReleaseTargetInput, error) {
	return nil, errNotImplemented
}

// ResolveSelections expands picker tokens into release targets.
func ResolveSelections(ctx context.Context, client CatalogClient, selections []string) ([]*pb.ReleaseTargetInput, error) {
	return nil, errNotImplemented
}
