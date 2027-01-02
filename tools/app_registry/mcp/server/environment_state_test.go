package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/tools/app_registry/releasescope"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

func envStateObserved(syncSt, health string) *pb.LatestSyncStatus {
	return &pb.LatestSyncStatus{Applicability: pb.SyncApplicability_SYNC_APPLICABILITY_OBSERVED,
		SyncStatus: syncSt, HealthStatus: health, OperationPhase: "Succeeded", ObservedAt: 1700}
}

func envStateEntry(id, env, appID, chartID, artifactID, version string, ls *pb.LatestSyncStatus) *pb.EnvironmentStateEntry {
	return &pb.EnvironmentStateEntry{
		Promotion: &pb.Promotion{PromotionId: id, EnvironmentKey: env, AppId: appID, ChartId: chartID,
			ArtifactId: artifactID, Version: version, State: pb.PromotionState_PROMOTION_STATE_ACTIVE},
		Artifact:   &pb.Artifact{ArtifactId: artifactID, Version: version},
		LatestSync: ls,
	}
}

// newEnvStateTestRegistry extends the resolver fixture with current state
// in dev and staging; prod has only firmware.
func newEnvStateTestRegistry(t *testing.T) (*discoveryFakeRegistry, *RegistryClient) {
	t.Helper()
	f, reg := newResolveTestRegistry(t)
	notApplicable := &pb.LatestSyncStatus{Applicability: pb.SyncApplicability_SYNC_APPLICABILITY_NOT_APPLICABLE}
	notObserved := &pb.LatestSyncStatus{Applicability: pb.SyncApplicability_SYNC_APPLICABILITY_NOT_OBSERVED}

	chart := envStateEntry("p-dev-chart", "dev", "", "c-both", "art-chart-2", "v2.0.0", notObserved)
	stagingAPI := envStateEntry("p-stg-api", "staging", "a-api", "", "art-api-1", "v1.1.0", envStateObserved("OutOfSync", "Degraded"))
	stagingAPI.Promotion.IsOverride = true

	f.EnvState["dev"] = []*pb.EnvironmentStateEntry{
		envStateEntry("p-dev-api", "dev", "a-api", "", "art-api-2", "v1.2.0", envStateObserved("Synced", "Healthy")),
		envStateEntry("p-dev-fw", "dev", "a-fw", "", "art-fw-7", "v0.7.0", notApplicable),
		chart,
	}
	f.EnvState["staging"] = []*pb.EnvironmentStateEntry{stagingAPI}
	// No latest_sync: firmware must still report not applicable.
	f.EnvState["prod"] = []*pb.EnvironmentStateEntry{
		envStateEntry("p-prod-fw", "prod", "a-fw", "", "art-fw-6", "v0.6.0", nil),
	}
	return f, reg
}

func envStateRead(t *testing.T, reg *RegistryClient, in getEnvironmentStateIn) getEnvironmentStateOut {
	t.Helper()
	out, err := ReadEnvironmentState(discoveryCallerCtx(resolveTestToken), reg, in)
	if err != nil {
		t.Fatalf("ReadEnvironmentState(%+v): %v", in, err)
	}
	return out
}

func envStateByPromotion(out getEnvironmentStateOut) map[string]EnvironmentStateEntryOut {
	m := map[string]EnvironmentStateEntryOut{}
	for _, e := range out.Entries {
		m[e.PromotionID] = e
	}
	return m
}

func TestEnvStateEnvironmentModeMirrorsRegistry(t *testing.T) {
	f, reg := newEnvStateTestRegistry(t)
	out := envStateRead(t, reg, getEnvironmentStateIn{Environment: "dev"})
	if out.Mode != "environment" || out.More || out.NextCursor != "" {
		t.Fatalf("mode/paging = %q %v %q", out.Mode, out.More, out.NextCursor)
	}
	if len(out.Entries) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(out.Entries), out.Entries)
	}
	got := envStateByPromotion(out)

	want := EnvironmentStateEntryOut{Environment: "dev", Name: "manmanv2-api", Kind: "image", Domain: "manmanv2",
		Version: "v1.2.0", ArtifactID: "art-api-2", PromotionID: "p-dev-api", Outcome: "active",
		SyncApplicability: "observed", SyncStatus: "Synced", HealthStatus: "Healthy", OperationPhase: "Succeeded", ObservedAt: 1700}
	if api := got["p-dev-api"]; fmt.Sprintf("%+v", api) != fmt.Sprintf("%+v", want) {
		t.Fatalf("api entry\n got %+v\nwant %+v", api, want)
	}

	fw := got["p-dev-fw"]
	if fw.Kind != "firmware" || fw.Name != "leaflab-sensor" || fw.Domain != "leaflab" ||
		fw.SyncStatus != "not_applicable" || fw.HealthStatus != "not_applicable" || fw.SyncApplicability != "not_applicable" {
		t.Fatalf("firmware entry = %+v", fw)
	}

	ch := got["p-dev-chart"]
	if ch.Kind != "chart" || ch.Name != "manmanv2-worker" || ch.Version != "v2.0.0" ||
		ch.SyncStatus != "not_observed" || ch.HealthStatus != "not_observed" {
		t.Fatalf("chart entry = %+v", ch)
	}
	if n := f.CallCount("GetEnvironmentState"); n != 1 {
		t.Fatalf("GetEnvironmentState called %d times, want 1", n)
	}
	if n := f.CallCount("GetPromotionDetails"); n != 0 {
		t.Fatalf("GetPromotionDetails called %d times; sync/health must come from GetEnvironmentState", n)
	}
	resolveTestAssertCallerOnly(t, f)
}

func TestEnvStateOverrideAndFirmwareForcedNotApplicable(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	stg := envStateRead(t, reg, getEnvironmentStateIn{Environment: "staging"})
	if len(stg.Entries) != 1 || !stg.Entries[0].IsOverride || stg.Entries[0].SyncStatus != "OutOfSync" ||
		stg.Entries[0].HealthStatus != "Degraded" {
		t.Fatalf("staging = %+v", stg.Entries)
	}
	prod := envStateRead(t, reg, getEnvironmentStateIn{Environment: "prod"})
	if len(prod.Entries) != 1 || prod.Entries[0].SyncStatus != "not_applicable" || prod.Entries[0].HealthStatus != "not_applicable" {
		t.Fatalf("prod firmware = %+v", prod.Entries)
	}
}

func TestEnvStateDomainFilter(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	out := envStateRead(t, reg, getEnvironmentStateIn{Environment: "dev", Domain: "leaflab"})
	if len(out.Entries) != 1 || out.Entries[0].PromotionID != "p-dev-fw" {
		t.Fatalf("leaflab entries = %+v", out.Entries)
	}
	empty := envStateRead(t, reg, getEnvironmentStateIn{Environment: "dev", Domain: "fcm"})
	if empty.Entries == nil || len(empty.Entries) != 0 {
		t.Fatalf("fcm entries = %#v, want empty non-nil", empty.Entries)
	}
}

func TestEnvStateUnknownEnvironmentAndDomain(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	_, err := ReadEnvironmentState(ctx, reg, getEnvironmentStateIn{Environment: "qa"})
	resolveTestUnknown(t, err, "environment", "qa", []string{"dev", "staging", "prod"})
	_, err = ReadEnvironmentState(ctx, reg, getEnvironmentStateIn{Environment: "dev", Domain: "nope"})
	resolveTestUnknown(t, err, "domain", "nope", []string{"fcm", "leaflab", "manmanv2", "retired"})
}

// An override is reported by is_override alone; the entry's JSON carries no
// drift list.
func TestEnvStateEntryJSONHasNoDriftField(t *testing.T) {
	b, err := json.Marshal(EnvironmentStateEntryOut{Environment: "dev", Name: "manmanv2-api", Kind: "image",
		PromotionID: "p-dev-api", IsOverride: true})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, "drift") || !strings.Contains(s, `"is_override":true`) {
		t.Fatalf("entry JSON = %s, want is_override and no drift", s)
	}
}

func TestEnvStateTargetModeRankOrderAndNeverPromoted(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	out := envStateRead(t, reg, getEnvironmentStateIn{Name: "manmanv2-api"})
	if out.Mode != "target" {
		t.Fatalf("mode = %q", out.Mode)
	}
	var envs []string
	for _, e := range out.Entries {
		envs = append(envs, e.Environment)
		if e.Name != "manmanv2-api" || e.Kind != "image" || e.Domain != "manmanv2" {
			t.Fatalf("entry identity = %+v", e)
		}
	}
	if !slices.Equal(envs, []string{"dev", "staging", "prod"}) {
		t.Fatalf("environments = %v, want rank order without archived", envs)
	}
	dev, stg, prod := out.Entries[0], out.Entries[1], out.Entries[2]
	if dev.NeverPromoted || dev.Version != "v1.2.0" || dev.PromotionID != "p-dev-api" || dev.SyncStatus != "Synced" {
		t.Fatalf("dev = %+v", dev)
	}
	if stg.NeverPromoted || stg.Version != "v1.1.0" || stg.HealthStatus != "Degraded" {
		t.Fatalf("staging = %+v", stg)
	}
	if !prod.NeverPromoted || prod.Version != "" || prod.PromotionID != "" || prod.ArtifactID != "" {
		t.Fatalf("prod = %+v, want never_promoted", prod)
	}
}

func TestEnvStateTargetModeFirmwareNotApplicable(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	out := envStateRead(t, reg, getEnvironmentStateIn{Name: "leaflab-sensor"})
	if len(out.Entries) != 3 {
		t.Fatalf("entries = %+v", out.Entries)
	}
	for _, e := range out.Entries {
		if e.Kind != "firmware" || e.SyncStatus != "not_applicable" || e.HealthStatus != "not_applicable" {
			t.Fatalf("firmware %s entry = %+v", e.Environment, e)
		}
	}
	if !out.Entries[1].NeverPromoted || out.Entries[0].Version != "v0.7.0" || out.Entries[2].Version != "v0.6.0" {
		t.Fatalf("firmware versions/never_promoted = %+v", out.Entries)
	}
}

func TestEnvStateTargetModeAmbiguousAndUnknownNames(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	_, err := ReadEnvironmentState(ctx, reg, getEnvironmentStateIn{Name: "manmanv2-worker"})
	var amb *AmbiguousKindError
	if !errors.As(err, &amb) || !slices.Equal(amb.Kinds, []string{"chart", "image"}) {
		t.Fatalf("got %v, want AmbiguousKindError listing chart, image", err)
	}

	out := envStateRead(t, reg, getEnvironmentStateIn{Name: "manmanv2-worker", Kind: "chart"})
	if out.Entries[0].PromotionID != "p-dev-chart" || out.Entries[0].Kind != "chart" ||
		!out.Entries[1].NeverPromoted || !out.Entries[2].NeverPromoted {
		t.Fatalf("chart across envs = %+v", out.Entries)
	}
	img := envStateRead(t, reg, getEnvironmentStateIn{Name: "manmanv2-worker", Kind: "image"})
	for _, e := range img.Entries {
		if !e.NeverPromoted || e.Kind != "image" {
			t.Fatalf("worker image entry = %+v, want never promoted", e)
		}
	}

	_, err = ReadEnvironmentState(ctx, reg, getEnvironmentStateIn{Name: "nope"})
	resolveTestUnknown(t, err, "name", "nope",
		[]string{"fcm-bot", "leaflab-sensor", "manmanv2-api", "manmanv2-cli", "manmanv2-worker", "retired-gone"})
}

func TestEnvStateInputValidation(t *testing.T) {
	_, reg := newEnvStateTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	for _, in := range []getEnvironmentStateIn{
		{},
		{Environment: "dev", Name: "manmanv2-api"},
		{Environment: "dev", Kind: "image"},
		{Name: "manmanv2-api", Domain: "manmanv2"},
	} {
		if _, err := ReadEnvironmentState(ctx, reg, in); err == nil {
			t.Errorf("%+v: want error", in)
		}
	}
}

func TestEnvStatePaginationExactlyOnceAndCursorBinding(t *testing.T) {
	f, reg := newEnvStateTestRegistry(t)
	const n = 2*MCPPageSize + 7
	var many []*pb.EnvironmentStateEntry
	for i := range n {
		many = append(many, envStateEntry(fmt.Sprintf("p-many-%03d", i), "staging", "a-api", "",
			fmt.Sprintf("art-%03d", i), "v1", envStateObserved("Synced", "Healthy")))
	}
	f.EnvState["staging"] = many

	seen := map[string]int{}
	cursor, pages, firstCursor := "", 0, ""
	for {
		out := envStateRead(t, reg, getEnvironmentStateIn{Environment: "staging", Cursor: cursor})
		pages++
		if len(out.Entries) > MCPPageSize {
			t.Fatalf("page of %d > %d", len(out.Entries), MCPPageSize)
		}
		for _, e := range out.Entries {
			seen[e.PromotionID]++
		}
		if out.More != (out.NextCursor != "") {
			t.Fatalf("more=%v next_cursor=%q", out.More, out.NextCursor)
		}
		if !out.More {
			break
		}
		if firstCursor == "" {
			firstCursor = out.NextCursor
		}
		cursor = out.NextCursor
	}
	if pages != 3 || len(seen) != n {
		t.Fatalf("pages=%d distinct=%d, want 3 and %d", pages, len(seen), n)
	}
	for id, c := range seen {
		if c != 1 {
			t.Fatalf("%s returned %d times", id, c)
		}
	}

	ctx := discoveryCallerCtx(resolveTestToken)
	for _, in := range []getEnvironmentStateIn{
		{Name: "manmanv2-api", Cursor: firstCursor},
		{Environment: "staging", Domain: "manmanv2", Cursor: firstCursor},
		{Environment: "dev", Cursor: firstCursor},
	} {
		if _, err := ReadEnvironmentState(ctx, reg, in); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("%+v: got %v, want ErrInvalidCursor", in, err)
		}
	}
	foreign := EncodeCursor(GetPromotionToolName, envStateFilters{Mode: "environment", Environment: "staging"}, CursorState{Offset: 1})
	if _, err := ReadEnvironmentState(ctx, reg, getEnvironmentStateIn{Environment: "staging", Cursor: foreign}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("foreign-tool cursor: got %v", err)
	}
}

func TestEnvStateRegistryDenialPropagates(t *testing.T) {
	f, reg := newEnvStateTestRegistry(t)
	f.Denied[resolveTestToken] = true
	_, err := ReadEnvironmentState(discoveryCallerCtx(resolveTestToken), reg, getEnvironmentStateIn{Environment: "dev"})
	if status.Code(errors.Unwrap(err)) != codes.PermissionDenied {
		t.Fatalf("got %v, want PermissionDenied", err)
	}
}

// envStateRollbackPromotions answers dry-run Rollback client-side, accepting
// only a name+kind the fake's catalog holds.
type envStateRollbackPromotions struct {
	pb.PromotionRegistryClient
	fake *discoveryFakeRegistry
}

func (p envStateRollbackPromotions) Rollback(_ context.Context, in *pb.RollbackRequest, _ ...grpc.CallOption) (*pb.RollbackResponse, error) {
	if !in.GetDryRun() {
		return nil, status.Error(codes.FailedPrecondition, "dry run only")
	}
	for _, a := range p.fake.Apps {
		if a.GetFullName() == in.GetOwnerFullName() && releasescope.TargetKindFromApp(a) == in.GetKind() {
			return &pb.RollbackResponse{Promotion: &pb.Promotion{PromotionId: "rb-" + a.GetAppId()}}, nil
		}
	}
	for _, c := range p.fake.Charts {
		if c.GetFullName() == in.GetOwnerFullName() && in.GetKind() == pb.ArtifactKind_ARTIFACT_KIND_CHART {
			return &pb.RollbackResponse{Promotion: &pb.Promotion{PromotionId: "rb-" + c.GetChartId()}}, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "no %v target %q", in.GetKind(), in.GetOwnerFullName())
}

func TestEnvStateIdentifierRoundTrip(t *testing.T) {
	f, reg := newEnvStateTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	out := envStateRead(t, reg, getEnvironmentStateIn{Environment: "dev"})
	for _, e := range out.Entries {
		f.Artifacts[e.ArtifactID] = &pb.Artifact{ArtifactId: e.ArtifactID, Version: e.Version}
		f.PromotionDetails[e.PromotionID] = &pb.PromotionDetails{Promotion: &pb.Promotion{PromotionId: e.PromotionID,
			ArtifactId: e.ArtifactID, Version: e.Version, EnvironmentKey: "dev"}, ToVersion: e.Version}
	}
	rt := *reg
	rt.Promotion = envStateRollbackPromotions{PromotionRegistryClient: reg.Promotion, fake: f}

	for _, e := range out.Entries {
		prev, err := previewPromote(ctx, &rt, promoteIn{ArtifactID: e.ArtifactID, Environment: "staging", IdempotencyKey: "k"})
		if err != nil || prev.To.ArtifactID != e.ArtifactID || prev.To.Version != e.Version {
			t.Fatalf("promote preview of %s: %+v %v", e.ArtifactID, prev, err)
		}
		rep, err := ReadPromotion(ctx, &rt, testUIBase, e.PromotionID)
		if err != nil || rep.PromotionID != e.PromotionID || rep.ToVersion != e.Version {
			t.Fatalf("get_promotion of %s: %+v %v", e.PromotionID, rep, err)
		}
		rb, err := previewRollback(ctx, &rt, rollbackIn{OwnerFullName: e.Name, Kind: e.Kind, Environment: "dev", IdempotencyKey: "k"})
		if err != nil || rb.Target.OwnerFullName != e.Name || rb.Target.Kind != e.Kind {
			t.Fatalf("rollback preview of %s/%s: %+v %v", e.Name, e.Kind, rb, err)
		}
	}
}

func TestEnvStateToolOverMCP(t *testing.T) {
	f, reg := newEnvStateTestRegistry(t)
	s := newRollbackSession(t, reg, "envstate")
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: GetEnvironmentStateToolName,
		Arguments: map[string]any{"name": "leaflab-sensor"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %s", err, resultText(res))
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out getEnvironmentStateOut
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if out.Mode != "target" || len(out.Entries) != 3 || out.More || !strings.Contains(string(raw), `"next_cursor":""`) {
		t.Fatalf("out = %s", raw)
	}
	for _, c := range f.Calls() {
		if c.Auth != "Bearer tok-envstate" {
			t.Fatalf("%s carried %q, want the caller's token", c.Method, c.Auth)
		}
	}
}
