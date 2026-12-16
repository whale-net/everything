package releasescope

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// Unit tests for ResolveScope's "all" / single-domain / comma-list grammar,
// including default demo-domain exclusion and malformed/ambiguous entries.

// The generated registry client must satisfy the narrow interface.
var _ CatalogClient = pb.AppRegistryClient(nil)

// scopeTestClient is a CatalogClient stand-in feeding a fixed catalog.
type scopeTestClient struct {
	apps   []*pb.App
	charts []*pb.Chart
}

func (f *scopeTestClient) ListApps(ctx context.Context, in *pb.ListAppsRequest, opts ...grpc.CallOption) (*pb.ListAppsResponse, error) {
	return &pb.ListAppsResponse{Apps: f.apps}, nil
}

func (f *scopeTestClient) ListCharts(ctx context.Context, in *pb.ListChartsRequest, opts ...grpc.CallOption) (*pb.ListChartsResponse, error) {
	return &pb.ListChartsResponse{Charts: f.charts}, nil
}

// scopeTestCatalog is a mixed apps+charts catalog spanning two domains
// (including "demo", the domain FR1's default "all" exclusion applies to)
// plus one deliberately ambiguous short name ("worker" exists in both
// "platform" and "demo").
func scopeTestCatalog() ([]*pb.App, []*pb.Chart) {
	apps := []*pb.App{
		{AppId: "a1", FullName: "platform-worker", Name: "worker", Domain: "platform", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "service"},
		{AppId: "a2", FullName: "platform-api", Name: "api", Domain: "platform", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "service"},
		{AppId: "a3", FullName: "demo-worker", Name: "worker", Domain: "demo", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "service"},
		// archived: must never resolve, in any scope form.
		{AppId: "a4", FullName: "platform-archived", Name: "archived", Domain: "platform", Status: pb.AppStatus_APP_STATUS_ARCHIVED, AppType: "service"},
	}
	charts := []*pb.Chart{
		{ChartId: "c1", FullName: "platform-chart", Name: "chart", Domain: "platform", Status: pb.AppStatus_APP_STATUS_ACTIVE},
		{ChartId: "c2", FullName: "demo-chart", Name: "chart", Domain: "demo", Status: pb.AppStatus_APP_STATUS_ACTIVE},
	}
	return apps, charts
}

func fullNames(targets []*pb.ReleaseTargetInput) []string {
	out := make([]string, 0, len(targets))
	for _, tgt := range targets {
		out = append(out, tgt.GetOwnerFullName())
	}
	return out
}

func containsAll(got []string, want ...string) bool {
	set := make(map[string]bool, len(got))
	for _, g := range got {
		set[g] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

// --- FR1: "all" scope ----------------------------------------------------

func TestResolveReleaseScope_All_DefaultExcludesDemoDomain(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveScope(context.Background(), registry, "all", false)
	if err != nil {
		t.Fatalf("ResolveScope(all) error: %v", err)
	}

	names := fullNames(targets)
	if !containsAll(names, "platform-worker", "platform-api", "platform-chart") {
		t.Errorf("expected all active non-demo apps/charts, got %v", names)
	}
	for _, n := range names {
		if strings.HasPrefix(n, "demo-") {
			t.Errorf("scope \"all\" without include_demo must exclude demo targets, got %v", names)
		}
		if n == "platform-archived" {
			t.Errorf("scope \"all\" must exclude archived apps, got %v", names)
		}
	}
}

func TestResolveReleaseScope_All_IncludeDemo_ResolvesDemoTargetsToo(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveScope(context.Background(), registry, "all", true)
	if err != nil {
		t.Fatalf("ResolveScope(all, includeDemo) error: %v", err)
	}

	names := fullNames(targets)
	if !containsAll(names, "demo-worker", "demo-chart", "platform-worker", "platform-chart") {
		t.Errorf("expected demo targets included alongside platform targets, got %v", names)
	}
}

func TestResolveReleaseScope_All_CaseInsensitive(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveScope(context.Background(), registry, "ALL", false)
	if err != nil {
		t.Fatalf("ResolveScope(ALL) error: %v", err)
	}
	if len(targets) == 0 {
		t.Fatal("expected \"ALL\" to resolve case-insensitively like \"all\"")
	}
}

// --- FR1: single domain scope ---------------------------------------------

func TestResolveReleaseScope_SingleDomain_ResolvesEveryTargetInThatDomain(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveScope(context.Background(), registry, "platform", false)
	if err != nil {
		t.Fatalf("ResolveScope(platform) error: %v", err)
	}

	names := fullNames(targets)
	if !containsAll(names, "platform-worker", "platform-api", "platform-chart") {
		t.Errorf("expected every active platform app/chart, got %v", names)
	}
	for _, n := range names {
		if n == "platform-archived" {
			t.Errorf("domain scope must exclude archived apps, got %v", names)
		}
	}
}

// A domain named explicitly (not via "all") must NOT be demo-filtered --
// only "all"'s default exclusion applies to the demo domain (matches
// release.yml's include_demo semantics, per ResolveScope's doc
// comment).
func TestResolveReleaseScope_ExplicitDemoDomain_IsNeverFiltered(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveScope(context.Background(), registry, "demo", false)
	if err != nil {
		t.Fatalf("ResolveScope(demo) error: %v", err)
	}

	names := fullNames(targets)
	if !containsAll(names, "demo-worker", "demo-chart") {
		t.Errorf("an explicit \"demo\" domain scope must resolve demo targets even with includeDemo=false, got %v", names)
	}
}

// --- FR1: comma-separated list scope --------------------------------------

func TestResolveReleaseScope_CommaList_MixesFullNamesDomainsAndShortNames(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	// "platform-api" (full name), "demo" (a whole domain as one list
	// entry), "chart" would be ambiguous (matches both platform-chart and
	// demo-chart by short name) so use the unambiguous full name instead
	// where a short name is intentionally tested separately below.
	targets, err := ResolveScope(context.Background(), registry, "platform-api, demo", false)
	if err != nil {
		t.Fatalf("ResolveScope(comma-list) error: %v", err)
	}

	names := fullNames(targets)
	if !containsAll(names, "platform-api", "demo-worker", "demo-chart") {
		t.Errorf("expected the full-name entry plus every target in the domain entry, got %v", names)
	}
	if len(names) != 3 {
		t.Errorf("expected exactly 3 resolved targets, got %v", names)
	}
}

func TestResolveReleaseScope_CommaList_UnambiguousShortName_Resolves(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	// "api" is unique across the whole catalog (only platform-api).
	targets, err := ResolveScope(context.Background(), registry, "api", false)
	if err != nil {
		t.Fatalf("ResolveScope(api) error: %v", err)
	}
	names := fullNames(targets)
	if len(names) != 1 || names[0] != "platform-api" {
		t.Errorf("expected the unambiguous short name to resolve to platform-api, got %v", names)
	}
}

func TestResolveReleaseScope_CommaList_MalformedEntries_ExtraCommasAndWhitespaceIgnored(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveScope(context.Background(), registry, "  platform-api ,, platform-chart ,  ", false)
	if err != nil {
		t.Fatalf("ResolveScope with stray commas/whitespace error: %v", err)
	}
	names := fullNames(targets)
	if !containsAll(names, "platform-api", "platform-chart") || len(names) != 2 {
		t.Errorf("expected stray commas/whitespace to be tolerated and empty entries skipped, got %v", names)
	}
}

func TestResolveReleaseScope_CommaList_AmbiguousShortName_IsRejected(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	// "worker" matches both platform-worker and demo-worker by short name.
	_, err := ResolveScope(context.Background(), registry, "worker", false)
	if err == nil {
		t.Fatal("expected an error for an ambiguous short name, got nil")
	}
	if !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("expected an \"ambiguous\" error, got: %v", err)
	}
}

func TestResolveReleaseScope_CommaList_UnknownEntry_IsRejected(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	_, err := ResolveScope(context.Background(), registry, "platform-api, does-not-exist", false)
	if err == nil {
		t.Fatal("expected an error for an unknown scope entry, got nil")
	}
	if !strings.Contains(err.Error(), "does-not-exist") {
		t.Errorf("expected the invalid entry to be named in the error, got: %v", err)
	}
}

func TestResolveReleaseScope_ArchivedApp_NeverResolvesByFullName(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	_, err := ResolveScope(context.Background(), registry, "platform-archived", false)
	if err == nil {
		t.Fatal("expected an archived app to be unreleasable (not found in the catalog), got nil")
	}
}

// --- cli/binary apps release as IMAGE-kind targets --------------------------
//
// cli/binary apps (AppType "cli"/"binary") ARE releasable through this
// screen: FinalizePublish's cliBinaryTargets map (worker/release/
// finalize.go) already routes known cli apps like "tools-release_helper_go"
// and "tools-app-registry" to an S3 binary publish instead of a GHCR image
// retag, and ResolvePlan (worker/release/plan.go) passes AppType straight
// through to `release_helper_go plan` regardless of the target's declared
// Kind. What matters is that targetsFromAppsAndCharts sends Kind
// ARTIFACT_KIND_IMAGE for every app target (never BINARY/FIRMWARE) --
// TriggerRelease only accepts IMAGE/CHART (server/handlers/release.go), so
// sending BINARY would make it reject the whole batch outright and hide
// release support that already exists end to end.

func TestResolveReleaseScope_All_CliAppResolvesAsImageKind(t *testing.T) {
	apps := []*pb.App{
		{AppId: "a1", FullName: "tools-app-registry", Name: "app-registry", Domain: "tools", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "service"},
		{AppId: "a2", FullName: "tools-release_helper_go", Name: "release_helper_go", Domain: "tools", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "cli"},
	}
	registry := &scopeTestClient{apps: apps}

	targets, err := ResolveScope(context.Background(), registry, "all", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	names := fullNames(targets)
	if len(names) != 2 {
		t.Fatalf("expected both the service and cli apps included in \"all\", got %v", names)
	}
	for _, tgt := range targets {
		if tgt.GetKind() != pb.ArtifactKind_ARTIFACT_KIND_IMAGE {
			t.Errorf("target %s: expected Kind ARTIFACT_KIND_IMAGE (never BINARY), got %v", tgt.GetOwnerFullName(), tgt.GetKind())
		}
	}
}

func TestResolveReleaseScope_FullName_CliApp_ResolvesAsImageKind(t *testing.T) {
	apps := []*pb.App{
		{AppId: "a1", FullName: "tools-release_helper_go", Name: "release_helper_go", Domain: "tools", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "cli"},
	}
	registry := &scopeTestClient{apps: apps}

	targets, err := ResolveScope(context.Background(), registry, "tools-release_helper_go", true)
	if err != nil {
		t.Fatalf("unexpected error resolving a cli app by full name: %v", err)
	}
	if len(targets) != 1 || targets[0].GetKind() != pb.ArtifactKind_ARTIFACT_KIND_IMAGE {
		t.Errorf("expected one ARTIFACT_KIND_IMAGE target for the cli app, got %v", targets)
	}
}

func TestResolveSelectedTargets_DomainToken_IncludesCliAppAsImageKind(t *testing.T) {
	apps := []*pb.App{
		{AppId: "a1", FullName: "tools-app-registry", Name: "app-registry", Domain: "tools", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "service"},
		{AppId: "a2", FullName: "tools-release_helper_go", Name: "release_helper_go", Domain: "tools", Status: pb.AppStatus_APP_STATUS_ACTIVE, AppType: "cli"},
	}
	registry := &scopeTestClient{apps: apps}

	targets, err := ResolveSelections(context.Background(), registry, []string{"domain:tools"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	names := fullNames(targets)
	if len(names) != 2 {
		t.Fatalf("expected both apps included in the domain selection, got %v", names)
	}
	for _, tgt := range targets {
		if tgt.GetKind() != pb.ArtifactKind_ARTIFACT_KIND_IMAGE {
			t.Errorf("target %s: expected Kind ARTIFACT_KIND_IMAGE, got %v", tgt.GetOwnerFullName(), tgt.GetKind())
		}
	}
}

// --- edge cases ------------------------------------------------------------

func TestResolveReleaseScope_EmptyScope_IsRejected(t *testing.T) {
	registry := &scopeTestClient{}

	_, err := ResolveScope(context.Background(), registry, "   ", false)
	if err == nil {
		t.Fatal("expected an error for an empty/whitespace-only scope, got nil")
	}
}

func TestResolveReleaseScope_All_ResolvesToNothing_IsRejected(t *testing.T) {
	// Every app/chart is in the demo domain; excluding it by default
	// leaves nothing releasable.
	apps := []*pb.App{{AppId: "a1", FullName: "demo-worker", Name: "worker", Domain: "demo", Status: pb.AppStatus_APP_STATUS_ACTIVE}}
	registry := &scopeTestClient{apps: apps}

	_, err := ResolveScope(context.Background(), registry, "all", false)
	if err == nil {
		t.Fatal("expected scope \"all\" resolving to nothing (all-demo catalog, demo excluded by default) to error, got nil")
	}
}

// --- ResolveSelections (the checkbox-tree picker) ---

// This directly unit-tests ResolveSelections --
// the picker's "domain:<name>" | "app:<full_name>" | "chart:<full_name>"
// token grammar, the picker's counterpart to ResolveScope's
// comma-string grammar above. Reuses scopeTestCatalog/scopeTestClient.

func TestResolveSelectedTargets_DomainToken_ResolvesEverythingUnderIt(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveSelections(context.Background(), registry, []string{"domain:platform"})
	if err != nil {
		t.Fatalf("ResolveSelections: %v", err)
	}
	names := fullNames(targets)
	if !containsAll(names, "platform-worker", "platform-api", "platform-chart") {
		t.Errorf("expected every active platform app/chart, got %v", names)
	}
	if len(names) != 3 {
		t.Errorf("expected exactly 3 targets (platform-archived must never resolve), got %v", names)
	}
}

func TestResolveSelectedTargets_AppToken_DoesNotRequireItsChart(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	// The user's explicit requirement: picking one chart never implies or
	// requires picking its member apps, and vice versa -- an app token
	// alone must resolve to exactly that one app, nothing else.
	targets, err := ResolveSelections(context.Background(), registry, []string{"app:platform-worker"})
	if err != nil {
		t.Fatalf("ResolveSelections: %v", err)
	}
	if names := fullNames(targets); len(names) != 1 || names[0] != "platform-worker" {
		t.Errorf("expected exactly [platform-worker], got %v", names)
	}
}

func TestResolveSelectedTargets_ChartToken_DoesNotRequireItsApps(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveSelections(context.Background(), registry, []string{"chart:platform-chart"})
	if err != nil {
		t.Fatalf("ResolveSelections: %v", err)
	}
	if names := fullNames(targets); len(names) != 1 || names[0] != "platform-chart" {
		t.Errorf("expected exactly [platform-chart], got %v", names)
	}
}

func TestResolveSelectedTargets_MixedTokens_UnionsAcrossKinds(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	targets, err := ResolveSelections(context.Background(), registry, []string{
		"app:platform-api", "chart:demo-chart", "domain:demo",
	})
	if err != nil {
		t.Fatalf("ResolveSelections: %v", err)
	}
	names := fullNames(targets)
	if !containsAll(names, "platform-api", "demo-chart", "demo-worker") {
		t.Errorf("expected the union of all three selections (with demo-chart deduplicated against domain:demo), got %v", names)
	}
	if len(names) != 3 {
		t.Errorf("expected exactly 3 deduplicated targets, got %v", names)
	}
}

func TestResolveSelectedTargets_UnknownApp_IsRejected(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	_, err := ResolveSelections(context.Background(), registry, []string{"app:nonexistent-app"})
	if err == nil {
		t.Fatal("expected an error for a selection naming a nonexistent app, got nil")
	}
}

func TestResolveSelectedTargets_MalformedToken_IsRejected(t *testing.T) {
	apps, charts := scopeTestCatalog()
	registry := &scopeTestClient{apps: apps, charts: charts}

	_, err := ResolveSelections(context.Background(), registry, []string{"platform-worker"})
	if err == nil {
		t.Fatal("expected an error for a token with no \"kind:\" prefix, got nil")
	}
}

func TestResolveSelectedTargets_NoSelections_IsRejected(t *testing.T) {
	registry := &scopeTestClient{}

	_, err := ResolveSelections(context.Background(), registry, nil)
	if err == nil {
		t.Fatal("expected an error when nothing is selected, got nil")
	}
}

// The UI sends IMAGE for every app type (firmware included); the server
// normalizes firmware by AppType.
func TestTargetsFromAppsAndCharts_AppsAlwaysImageKind(t *testing.T) {
	var apps []*pb.App
	for _, at := range []string{"service", "worker", "cli", "binary", "firmware"} {
		apps = append(apps, &pb.App{FullName: "demo-" + at, AppType: at})
	}
	for _, tgt := range targetsFromAppsAndCharts(apps, []*pb.Chart{{FullName: "demo-chart"}}) {
		want := pb.ArtifactKind_ARTIFACT_KIND_IMAGE
		if tgt.GetOwnerFullName() == "demo-chart" {
			want = pb.ArtifactKind_ARTIFACT_KIND_CHART
		}
		if tgt.GetKind() != want {
			t.Errorf("%s: kind %v, want %v", tgt.GetOwnerFullName(), tgt.GetKind(), want)
		}
	}
}

// --- FetchCatalog / target shape ------------------------------------------

// errCatalogClient fails whichever List RPC is configured to fail.
type errCatalogClient struct {
	scopeTestClient
	appsErr, chartsErr error
}

func (f *errCatalogClient) ListApps(ctx context.Context, in *pb.ListAppsRequest, opts ...grpc.CallOption) (*pb.ListAppsResponse, error) {
	if f.appsErr != nil {
		return nil, f.appsErr
	}
	return f.scopeTestClient.ListApps(ctx, in, opts...)
}

func (f *errCatalogClient) ListCharts(ctx context.Context, in *pb.ListChartsRequest, opts ...grpc.CallOption) (*pb.ListChartsResponse, error) {
	if f.chartsErr != nil {
		return nil, f.chartsErr
	}
	return f.scopeTestClient.ListCharts(ctx, in, opts...)
}

func TestFetchCatalog_KeepsOnlyActiveAppsAndCharts(t *testing.T) {
	apps, charts := scopeTestCatalog()
	charts = append(charts, &pb.Chart{ChartId: "c3", FullName: "platform-missing", Name: "missing", Domain: "platform", Status: pb.AppStatus_APP_STATUS_MISSING})
	cat, err := FetchCatalog(context.Background(), &scopeTestClient{apps: apps, charts: charts})
	if err != nil {
		t.Fatalf("FetchCatalog: %v", err)
	}
	for _, a := range cat.Apps {
		if a.GetStatus() != pb.AppStatus_APP_STATUS_ACTIVE {
			t.Errorf("non-active app %q in catalog", a.GetFullName())
		}
	}
	for _, c := range cat.Charts {
		if c.GetStatus() != pb.AppStatus_APP_STATUS_ACTIVE {
			t.Errorf("non-active chart %q in catalog", c.GetFullName())
		}
	}
	if len(cat.Apps) != 3 || len(cat.Charts) != 2 {
		t.Errorf("got %d apps / %d charts, want 3 / 2", len(cat.Apps), len(cat.Charts))
	}
}

func TestFetchCatalog_PropagatesListErrors(t *testing.T) {
	boom := errors.New("boom")
	for name, client := range map[string]*errCatalogClient{
		"ListApps":   {appsErr: boom},
		"ListCharts": {chartsErr: boom},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := FetchCatalog(context.Background(), client); !errors.Is(err, boom) {
				t.Fatalf("FetchCatalog err = %v, want wrapping %v", err, boom)
			}
			if _, err := ResolveScope(context.Background(), client, "all", false); !errors.Is(err, boom) {
				t.Fatalf("ResolveScope err = %v, want wrapping %v", err, boom)
			}
			if _, err := ResolveSelections(context.Background(), client, []string{"domain:platform"}); !errors.Is(err, boom) {
				t.Fatalf("ResolveSelections err = %v, want wrapping %v", err, boom)
			}
		})
	}
}

// Resolved targets carry only owner+kind: empty version_selection means the
// server's default patch bump, matching the UI's default selection.
func TestResolveScope_TargetsUseDefaultVersionSelectionAndAreSorted(t *testing.T) {
	apps, charts := scopeTestCatalog()
	targets, err := ResolveScope(context.Background(), &scopeTestClient{apps: apps, charts: charts}, "all", true)
	if err != nil {
		t.Fatalf("ResolveScope: %v", err)
	}
	want := []string{"demo-chart", "demo-worker", "platform-api", "platform-chart", "platform-worker"}
	if got := fullNames(targets); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("targets = %v, want %v", got, want)
	}
	for _, tgt := range targets {
		if tgt.GetVersionSelection() != "" || tgt.GetDigest() != "" || tgt.GetDev() {
			t.Errorf("target %q has non-default fields: %v", tgt.GetOwnerFullName(), tgt)
		}
	}
}

func TestTargetKindFromApp(t *testing.T) {
	cases := map[string]pb.ArtifactKind{
		"cli":      pb.ArtifactKind_ARTIFACT_KIND_BINARY,
		"binary":   pb.ArtifactKind_ARTIFACT_KIND_BINARY,
		"firmware": pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE,
		"service":  pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		"":         pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
	}
	for appType, want := range cases {
		if got := TargetKindFromApp(&pb.App{AppType: appType}); got != want {
			t.Errorf("TargetKindFromApp(%q) = %v, want %v", appType, got, want)
		}
	}
}
