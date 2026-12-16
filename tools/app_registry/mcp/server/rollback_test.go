package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// rollbackFakeKey is the registry's Rollback key: (environment, owner, kind).
type rollbackFakeKey struct {
	env, owner string
	kind       pb.ArtifactKind
}

// rollbackFakePromotions models the registry's Rollback: history per target
// (current last), dry-run reads, idempotency-key dedupe, and the above-dev
// reason rule. Other PromotionRegistry methods panic via the nil embed.
type rollbackFakePromotions struct {
	pb.PromotionRegistryClient
	mu      sync.Mutex
	history map[rollbackFakeKey][]*pb.Promotion
	byKey   map[string]*pb.RollbackResponse
	dryRuns int
	writes  int
	next    int
}

func (f *rollbackFakePromotions) Rollback(_ context.Context, in *pb.RollbackRequest, _ ...grpc.CallOption) (*pb.RollbackResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if in.GetEnvironmentKey() != "dev" && strings.TrimSpace(in.GetReason()) == "" {
		return nil, status.Error(codes.InvalidArgument, "reason is required above dev")
	}
	if !in.GetDryRun() {
		if r, ok := f.byKey[in.GetIdempotencyKey()]; ok {
			return r, nil
		}
	}
	k := rollbackFakeKey{in.GetEnvironmentKey(), in.GetOwnerFullName(), in.GetKind()}
	h := f.history[k]
	if len(h) < 2 {
		return nil, status.Error(codes.FailedPrecondition, "no prior promotion")
	}
	cur, prev := h[len(h)-1], h[len(h)-2]
	if in.GetDryRun() {
		f.dryRuns++
		return &pb.RollbackResponse{Promotion: prev, Superseded: cur, DryRun: true}, nil
	}
	f.writes++
	f.next++
	p := &pb.Promotion{
		PromotionId: fmt.Sprintf("rb-%d", f.next), EnvironmentKey: in.GetEnvironmentKey(),
		ArtifactId: prev.GetArtifactId(), Version: prev.GetVersion(), Digest: prev.GetDigest(),
		State: pb.PromotionState_PROMOTION_STATE_ACTIVE,
	}
	f.history[k] = append(h, p)
	resp := &pb.RollbackResponse{Promotion: p, Superseded: cur}
	f.byKey[in.GetIdempotencyKey()] = resp
	return resp, nil
}

// rollbackFakeArtifacts serves GetArtifact only.
type rollbackFakeArtifacts struct {
	pb.ArtifactRegistryClient
	arts map[string]*pb.Artifact
}

func (f *rollbackFakeArtifacts) GetArtifact(_ context.Context, in *pb.GetArtifactRequest, _ ...grpc.CallOption) (*pb.GetArtifactResponse, error) {
	if a, ok := f.arts[in.GetArtifactId()]; ok {
		return &pb.GetArtifactResponse{Artifact: a}, nil
	}
	return nil, status.Error(codes.NotFound, "artifact not found")
}

// rollbackFakeApps serves GetApp and a two-page ListCharts.
type rollbackFakeApps struct {
	pb.AppRegistryClient
	apps   map[string]*pb.App
	charts [][]*pb.Chart
}

func (f *rollbackFakeApps) GetApp(_ context.Context, in *pb.GetAppRequest, _ ...grpc.CallOption) (*pb.GetAppResponse, error) {
	if a, ok := f.apps[in.GetAppId()]; ok {
		return &pb.GetAppResponse{App: a}, nil
	}
	return nil, status.Error(codes.NotFound, "app not found")
}

func (f *rollbackFakeApps) ListCharts(_ context.Context, in *pb.ListChartsRequest, _ ...grpc.CallOption) (*pb.ListChartsResponse, error) {
	page := 0
	if tok := in.GetPage().GetPageToken(); tok != "" {
		fmt.Sscanf(tok, "p%d", &page)
	}
	resp := &pb.ListChartsResponse{Charts: f.charts[page], Page: &pb.PageResponse{}}
	if page+1 < len(f.charts) {
		resp.Page.NextPageToken = fmt.Sprintf("p%d", page+1)
	}
	return resp, nil
}

func rollbackPromo(id, artifactID, version string) *pb.Promotion {
	return &pb.Promotion{PromotionId: id, ArtifactId: artifactID, Version: version, Digest: "sha256:" + version,
		State: pb.PromotionState_PROMOTION_STATE_ACTIVE}
}

const (
	rbKindImage = pb.ArtifactKind_ARTIFACT_KIND_IMAGE
	rbKindChart = pb.ArtifactKind_ARTIFACT_KIND_CHART
)

// newRollbackFakeRegistry: demo-api (image) and demo-chart (chart) were each
// promoted twice to staging; demo-solo only once.
func newRollbackFakeRegistry() (*RegistryClient, *rollbackFakePromotions) {
	promos := &rollbackFakePromotions{
		history: map[rollbackFakeKey][]*pb.Promotion{
			{"staging", "demo-api", rbKindImage}: {
				rollbackPromo("p-api-1", "art-api-1", "v1.0.0"), rollbackPromo("p-api-2", "art-api-2", "v1.1.0")},
			{"staging", "demo-chart", rbKindChart}: {
				rollbackPromo("p-ch-1", "art-ch-1", "v0.1.0"), rollbackPromo("p-ch-2", "art-ch-2", "v0.2.0")},
			{"staging", "demo-solo", rbKindImage}: {rollbackPromo("p-solo-1", "art-solo-1", "v1.0.0")},
		},
		byKey: map[string]*pb.RollbackResponse{},
	}
	arts := &rollbackFakeArtifacts{arts: map[string]*pb.Artifact{
		"art-api-2":  {ArtifactId: "art-api-2", Kind: rbKindImage, AppId: "app-api"},
		"art-ch-2":   {ArtifactId: "art-ch-2", Kind: rbKindChart, ChartId: "chart-demo"},
		"art-solo-1": {ArtifactId: "art-solo-1", Kind: rbKindImage, AppId: "app-solo"},
	}}
	apps := &rollbackFakeApps{
		apps: map[string]*pb.App{
			"app-api":  {AppId: "app-api", FullName: "demo-api"},
			"app-solo": {AppId: "app-solo", FullName: "demo-solo"},
		},
		// The chart sits on the second page, so resolution must follow the token.
		charts: [][]*pb.Chart{
			{{ChartId: "chart-other", FullName: "other-chart"}},
			{{ChartId: "chart-demo", FullName: "demo-chart"}},
		},
	}
	return &RegistryClient{Promotion: promos, Artifact: arts, App: apps}, promos
}

// newRollbackSession serves the real tool over the authenticated HTTP
// transport against reg, connected as subject.
func newRollbackSession(t *testing.T, reg *RegistryClient, subject string) *mcp.ClientSession {
	t.Helper()
	confirmer, err := confirm.New([]byte(strings.Repeat("k", confirm.MinKeyLen)), confirm.MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(reg, testUIBase, confirmer, sdktrace.NewTracerProvider().Tracer("test"),
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(NewHandler(mh, fakeVerifier{"tok-" + subject: {Subject: subject}}, "https://issuer.example", ""))
	t.Cleanup(ts.Close)
	s, err := connectHTTP(ts.URL, "tok-"+subject)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// callRollbackTool returns the decoded outcome, or the tool error text.
func callRollbackTool(t *testing.T, s *mcp.ClientSession, args map[string]any) (rollbackOut, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: RollbackToolName, Arguments: args})
	if err != nil {
		t.Fatalf("rollback(%v): %v", args, err)
	}
	if res.IsError {
		return rollbackOut{}, resultText(res)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out rollbackOut
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out, ""
}

func rollbackArgs(kv ...any) map[string]any {
	m := map[string]any{"environment": "staging", "reason": "bad deploy", "idempotency_key": "k1"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestRollbackBothNamingFormsResolveSameTarget(t *testing.T) {
	for _, tc := range []struct {
		name, artifactID, owner, kind string
		wantFrom, wantTo              string
	}{
		{"image", "art-api-2", "demo-api", "image", "v1.1.0", "v1.0.0"},
		{"chart", "art-ch-2", "demo-chart", "chart", "v0.2.0", "v0.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, promos := newRollbackFakeRegistry()
			s := newRollbackSession(t, reg, "alice")
			byArt, errA := callRollbackTool(t, s, rollbackArgs("artifact_id", tc.artifactID))
			byName, errN := callRollbackTool(t, s, rollbackArgs("owner_full_name", tc.owner, "kind", tc.kind))
			if errA != "" || errN != "" {
				t.Fatalf("preview errors: artifact=%q name=%q", errA, errN)
			}
			if byArt.Pending == nil || byName.Pending == nil || byArt.Result != nil || byName.Result != nil {
				t.Fatalf("want pending previews only: %+v / %+v", byArt, byName)
			}
			a, b := byArt.Pending.Preview, byName.Pending.Preview
			want := rollbackTarget{OwnerFullName: tc.owner, Kind: tc.kind, Environment: "staging"}
			if a != b || a.Target != want {
				t.Errorf("previews differ or wrong target:\n artifact %+v\n name     %+v", a, b)
			}
			if a.From.Version != tc.wantFrom || a.To.Version != tc.wantTo {
				t.Errorf("transition %s -> %s, want %s -> %s", a.From.Version, a.To.Version, tc.wantFrom, tc.wantTo)
			}
			if promos.writes != 0 || promos.dryRuns != 2 {
				t.Errorf("preview wrote: writes=%d dryRuns=%d", promos.writes, promos.dryRuns)
			}
		})
	}
}

func TestRollbackNoPriorPromotionFails(t *testing.T) {
	reg, promos := newRollbackFakeRegistry()
	s := newRollbackSession(t, reg, "alice")
	for _, args := range []map[string]any{
		rollbackArgs("owner_full_name", "demo-solo", "kind", "image"),
		rollbackArgs("artifact_id", "art-solo-1"),
		rollbackArgs("owner_full_name", "demo-api", "kind", "image", "environment", "prod"),
	} {
		out, msg := callRollbackTool(t, s, args)
		if msg == "" || !strings.Contains(msg, "nothing to roll back") {
			t.Errorf("%v: got %+v err %q, want nothing-to-roll-back error", args, out, msg)
		}
	}
	if promos.writes != 0 {
		t.Fatalf("registry wrote %d rollbacks", promos.writes)
	}
}

func TestRollbackArgDriftRefused(t *testing.T) {
	reg, promos := newRollbackFakeRegistry()
	s := newRollbackSession(t, reg, "alice")
	pre, msg := callRollbackTool(t, s, rollbackArgs("owner_full_name", "demo-api", "kind", "image"))
	if msg != "" || pre.Pending == nil {
		t.Fatalf("preview: %q", msg)
	}
	tok := pre.Pending.ConfirmationToken
	for _, drift := range [][]any{
		{"reason", "different reason"},
		{"environment", "dev"},
		{"idempotency_key", "k2"},
		{"owner_full_name", "demo-solo"},
		{"artifact_id", "art-api-2", "owner_full_name", "", "kind", ""},
	} {
		args := rollbackArgs(append([]any{"owner_full_name", "demo-api", "kind", "image", "confirmation_token", tok}, drift...)...)
		if out, msg := callRollbackTool(t, s, args); msg == "" {
			t.Errorf("drift %v: confirmed anyway: %+v", drift, out)
		}
	}
	if promos.writes != 0 {
		t.Fatalf("drifted confirms wrote %d rollbacks", promos.writes)
	}

	other := newRollbackSession(t, reg, "bob")
	args := rollbackArgs("owner_full_name", "demo-api", "kind", "image", "confirmation_token", tok)
	if out, msg := callRollbackTool(t, other, args); msg == "" {
		t.Errorf("another caller confirmed alice's token: %+v", out)
	}
	if promos.writes != 0 {
		t.Fatalf("cross-caller confirm wrote %d rollbacks", promos.writes)
	}
}

func TestRollbackRetrySameKeyReturnsSamePromotion(t *testing.T) {
	reg, promos := newRollbackFakeRegistry()
	s := newRollbackSession(t, reg, "alice")
	base := rollbackArgs("owner_full_name", "demo-api", "kind", "image")
	pre, msg := callRollbackTool(t, s, base)
	if msg != "" {
		t.Fatal(msg)
	}
	base["confirmation_token"] = pre.Pending.ConfirmationToken
	first, msg := callRollbackTool(t, s, base)
	if msg != "" || first.Result == nil || first.Pending != nil {
		t.Fatalf("confirm: %+v err %q", first, msg)
	}
	r := *first.Result
	if r.PromotionID != "rb-1" || r.URL != "https://registry.example/promotions/rb-1" || r.State != "active" ||
		r.To.Version != "v1.0.0" || r.To.ArtifactID != "art-api-1" ||
		r.Target != (rollbackTarget{OwnerFullName: "demo-api", Kind: "image", Environment: "staging"}) {
		t.Errorf("result = %+v", r)
	}

	// Same token retried, and the artifact_id form with a fresh token and the
	// same key, both return the original rollback.
	again, msg := callRollbackTool(t, s, base)
	if msg != "" || again.Result == nil || again.Result.PromotionID != r.PromotionID {
		t.Errorf("retry: %+v err %q", again, msg)
	}
	artForm := rollbackArgs("artifact_id", "art-api-2")
	pre2, msg := callRollbackTool(t, s, artForm)
	if msg != "" {
		t.Fatalf("second preview: %q", msg)
	}
	artForm["confirmation_token"] = pre2.Pending.ConfirmationToken
	third, msg := callRollbackTool(t, s, artForm)
	if msg != "" || third.Result == nil || third.Result.PromotionID != r.PromotionID {
		t.Errorf("retry via artifact_id: %+v err %q", third, msg)
	}
	if promos.writes != 1 {
		t.Fatalf("registry created %d rollbacks, want 1", promos.writes)
	}
}

// The reason is sent as given; the registry's above-dev rule surfaces at
// preview and dev needs none.
func TestRollbackReasonRuleIsRegistryEnforced(t *testing.T) {
	reg, promos := newRollbackFakeRegistry()
	promos.history[rollbackFakeKey{"dev", "demo-api", rbKindImage}] = []*pb.Promotion{
		rollbackPromo("p-d-1", "art-api-1", "v1.0.0"), rollbackPromo("p-d-2", "art-api-2", "v1.1.0")}
	s := newRollbackSession(t, reg, "alice")

	noReason := rollbackArgs("owner_full_name", "demo-api", "kind", "image", "reason", "")
	if _, msg := callRollbackTool(t, s, noReason); !strings.Contains(msg, "reason is required above dev") {
		t.Errorf("staging without reason: err %q", msg)
	}
	noReason["environment"] = "dev"
	if out, msg := callRollbackTool(t, s, noReason); msg != "" || out.Pending == nil {
		t.Errorf("dev without reason: %+v err %q", out, msg)
	}
}

func TestRollbackInputValidation(t *testing.T) {
	reg, promos := newRollbackFakeRegistry()
	s := newRollbackSession(t, reg, "alice")
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{rollbackArgs("owner_full_name", "demo-api", "kind", "image", "idempotency_key", " "), "idempotency_key is required"},
		{rollbackArgs("owner_full_name", "demo-api", "kind", "image", "environment", ""), "environment is required"},
		{rollbackArgs(), "artifact_id or owner_full_name+kind is required"},
		{rollbackArgs("artifact_id", "art-api-2", "owner_full_name", "demo-api"), "not both"},
		{rollbackArgs("artifact_id", "art-api-2", "kind", "image"), "not both"},
		{rollbackArgs("owner_full_name", "demo-api"), "is not one of"},
		{rollbackArgs("owner_full_name", "demo-api", "kind", "unspecified"), "is not one of"},
		{rollbackArgs("owner_full_name", "demo-api", "kind", "widget"), "is not one of"},
		{rollbackArgs("artifact_id", "nope"), "GetArtifact"},
	} {
		if _, msg := callRollbackTool(t, s, tc.args); !strings.Contains(msg, tc.want) {
			t.Errorf("%v: err %q, want %q", tc.args, msg, tc.want)
		}
	}
	if promos.dryRuns != 0 || promos.writes != 0 {
		t.Fatalf("invalid input reached Rollback: dryRuns=%d writes=%d", promos.dryRuns, promos.writes)
	}
}

func TestParseRollbackKindCaseInsensitive(t *testing.T) {
	for in, want := range map[string]pb.ArtifactKind{
		"image": rbKindImage, " Chart ": rbKindChart, "BINARY": pb.ArtifactKind_ARTIFACT_KIND_BINARY,
	} {
		if got, err := parseRollbackKind(in); err != nil || got != want {
			t.Errorf("parseRollbackKind(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}
