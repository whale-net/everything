package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// fakePromotionClient serves GetPromotionDetails from a fixed map. Any other
// PromotionRegistry method (e.g. Promote) panics via the nil embed.
type fakePromotionClient struct {
	pb.PromotionRegistryClient
	mu    sync.Mutex
	promo map[string]*pb.PromotionDetails
	asked []string
}

func (f *fakePromotionClient) GetPromotionDetails(_ context.Context, in *pb.GetPromotionDetailsRequest, _ ...grpc.CallOption) (*pb.GetPromotionDetailsResponse, error) {
	f.mu.Lock()
	f.asked = append(f.asked, in.GetPromotionId())
	f.mu.Unlock()
	if d, ok := f.promo[in.GetPromotionId()]; ok {
		return &pb.GetPromotionDetailsResponse{Details: d}, nil
	}
	return nil, status.Error(codes.NotFound, "promotion not found")
}

func promoDetails(id string, st pb.PromotionState, oc pb.PromotionSyncOutcome, events ...*pb.PromotionSyncEvent) *pb.PromotionDetails {
	d := &pb.PromotionDetails{
		Promotion: &pb.Promotion{
			PromotionId: id, EnvironmentKey: "prod", AppId: "app-1", ArtifactId: "art-1",
			Repository: "ghcr.io/demo/api", Version: "v2", State: st,
		},
		RequestEvent: &pb.PromotionEvent{
			Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "alice", Reason: "ship it", OccurredAt: 1700000000,
		},
		FromVersion: "v1", ToVersion: "v2",
		WritebackLocation: "deploy/prod/values.yaml", WritebackCommitSha: "c0ffee",
		SyncEvents: events,
		Outcome:    oc,
	}
	if n := len(events); n > 0 {
		last := events[n-1]
		d.CurrentSyncStatus, d.CurrentHealthStatus, d.CurrentOperationPhase = last.SyncStatus, last.HealthStatus, last.OperationPhase
	}
	return d
}

func syncEv(source, sync, health, phase string, at int64) *pb.PromotionSyncEvent {
	return &pb.PromotionSyncEvent{Source: source, SyncStatus: sync, HealthStatus: health, OperationPhase: phase, OccurredAt: at}
}

const (
	psPending    = pb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL
	psActive     = pb.PromotionState_PROMOTION_STATE_ACTIVE
	psSuperseded = pb.PromotionState_PROMOTION_STATE_SUPERSEDED
	psFailed     = pb.PromotionState_PROMOTION_STATE_FAILED
	ocPending    = pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_PENDING
	ocHealthy    = pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNCED_HEALTHY
	ocSyncFailed = pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED
)

func newFakePromotionRegistry() (*RegistryClient, *fakePromotionClient) {
	f := &fakePromotionClient{promo: map[string]*pb.PromotionDetails{
		"p-healthy": promoDetails("p-healthy", psActive, ocHealthy,
			syncEv("refresh_triggered", "", "", "", 100),
			syncEv("poll_observed", "OutOfSync", "Progressing", "Running", 200),
			syncEv("poll_observed", "Synced", "Healthy", "Succeeded", 300)),
		"p-syncfail": promoDetails("p-syncfail", psActive, ocSyncFailed,
			syncEv("refresh_triggered", "", "", "", 100),
			syncEv("poll_observed", "Synced", "Degraded", "Failed", 200)),
		"p-inflight": promoDetails("p-inflight", psActive, ocPending,
			syncEv("refresh_triggered", "", "", "", 100)),
		"p-approval": promoDetails("p-approval", psPending, ocPending),
		"p-failed":   promoDetails("p-failed", psFailed, ocPending),
		"p-super":    promoDetails("p-super", psSuperseded, ocPending),
	}}
	return &RegistryClient{Promotion: f}, f
}

func TestReadPromotion(t *testing.T) {
	reg, _ := newFakePromotionRegistry()
	ctx := context.Background()

	got, err := ReadPromotion(ctx, reg, testUIBase, "p-healthy")
	if err != nil {
		t.Fatal(err)
	}
	want := PromotionReport{
		PromotionID: "p-healthy", URL: "https://registry.example/promotions/p-healthy",
		EnvironmentKey: "prod", AppID: "app-1", ArtifactID: "art-1", Repository: "ghcr.io/demo/api",
		State: "active", Action: "promote", RequestedBy: "alice", RequestedAt: 1700000000, Reason: "ship it",
		FromVersion: "v1", ToVersion: "v2",
		WritebackLocation: "deploy/prod/values.yaml", WritebackCommitSha: "c0ffee",
		SyncOutcome: "synced_healthy", CurrentSyncStatus: "Synced", CurrentHealthStatus: "Healthy", CurrentOperationPhase: "Succeeded",
		SyncHistory: []PromotionSyncEntry{
			{Source: "refresh_triggered", OccurredAt: 100},
			{Source: "poll_observed", SyncStatus: "OutOfSync", HealthStatus: "Progressing", OperationPhase: "Running", OccurredAt: 200},
			{Source: "poll_observed", SyncStatus: "Synced", HealthStatus: "Healthy", OperationPhase: "Succeeded", OccurredAt: 300},
		},
		Terminal: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("p-healthy:\n got %+v\nwant %+v", got, want)
	}

	for _, tc := range []struct {
		id, state, outcome string
		terminal           bool
	}{
		{"p-healthy", "active", "synced_healthy", true},
		{"p-syncfail", "active", "sync_failed", true},
		{"p-inflight", "active", "pending", false},
		{"p-approval", "pending_approval", "pending", false},
		{"p-failed", "failed", "pending", true},
		{"p-super", "superseded", "pending", true},
	} {
		out, err := ReadPromotion(ctx, reg, testUIBase, tc.id)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if out.State != tc.state || out.SyncOutcome != tc.outcome || out.Terminal != tc.terminal {
			t.Errorf("%s: state=%q outcome=%q terminal=%v; want %q %q %v",
				tc.id, out.State, out.SyncOutcome, out.Terminal, tc.state, tc.outcome, tc.terminal)
		}
	}

	// Pending approval is reported distinctly, never as active or pending sync.
	appr, _ := ReadPromotion(ctx, reg, testUIBase, "p-approval")
	if appr.State != "pending_approval" || appr.Terminal || appr.SyncHistory == nil || len(appr.SyncHistory) != 0 {
		t.Errorf("p-approval = %+v", appr)
	}

	if _, err := ReadPromotion(ctx, reg, testUIBase, "nope"); err == nil || !strings.Contains(err.Error(), "GetPromotionDetails") {
		t.Errorf("unknown id: err = %v", err)
	}
}

// History is passed through in the registry's oldest-first order, never re-sorted.
func TestReadPromotionHistoryOrder(t *testing.T) {
	reg, _ := newFakePromotionRegistry()
	out, err := ReadPromotion(context.Background(), reg, testUIBase, "p-healthy")
	if err != nil {
		t.Fatal(err)
	}
	var at []int64
	for _, e := range out.SyncHistory {
		at = append(at, e.OccurredAt)
	}
	if !reflect.DeepEqual(at, []int64{100, 200, 300}) {
		t.Errorf("history order = %v", at)
	}
	last := out.SyncHistory[len(out.SyncHistory)-1]
	if last.SyncStatus != out.CurrentSyncStatus || last.HealthStatus != out.CurrentHealthStatus {
		t.Errorf("last history entry %+v disagrees with current %q/%q", last, out.CurrentSyncStatus, out.CurrentHealthStatus)
	}
}

func TestReadPromotionFallbacks(t *testing.T) {
	// No promotion id or to_version on the wire: fall back to the requested id and artifact version.
	f := &fakePromotionClient{promo: map[string]*pb.PromotionDetails{
		"p-bare": {Promotion: &pb.Promotion{Version: "v9", State: psActive}},
	}}
	out, err := ReadPromotion(context.Background(), &RegistryClient{Promotion: f}, "", "p-bare")
	if err != nil {
		t.Fatal(err)
	}
	if out.PromotionID != "p-bare" || out.ToVersion != "v9" || out.URL != "" || out.Action != "" || out.Terminal {
		t.Errorf("p-bare = %+v", out)
	}
}

func callGetPromotion(t *testing.T, s *mcp.ClientSession, ref string) *mcp.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{
		Name: GetPromotionToolName, Arguments: map[string]any{"promotion": ref},
	})
	if err != nil {
		t.Fatalf("get_promotion(%q): %v", ref, err)
	}
	return res
}

// Over the authenticated MCP transport, an id and its pasted UI URL yield
// identical output, and a bad URL is refused before any registry call.
func TestGetPromotionToolIDAndURLIdentical(t *testing.T) {
	reg, f := newFakePromotionRegistry()
	tp := sdktrace.NewTracerProvider()
	srv := NewServer(reg, testUIBase, nil, tp.Tracer("test"), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(NewHandler(mh, fakeVerifier{"tok": {Subject: "alice"}}, "https://issuer.example", ""))
	defer ts.Close()
	s, err := connectHTTP(ts.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for _, id := range []string{"p-healthy", "p-syncfail", "p-approval"} {
		byID := callGetPromotion(t, s, id)
		byURL := callGetPromotion(t, s, "https://registry.example/promotions/"+id+"/?x=1")
		if byID.IsError || byURL.IsError {
			t.Fatalf("%s: tool error: id=%q url=%q", id, resultText(byID), resultText(byURL))
		}
		a, _ := json.Marshal(byID.StructuredContent)
		b, _ := json.Marshal(byURL.StructuredContent)
		if string(a) != string(b) {
			t.Errorf("%s: id and URL output differ:\n id  %s\n url %s", id, a, b)
		}
		var out PromotionReport
		if err := json.Unmarshal(a, &out); err != nil || out.PromotionID != id {
			t.Errorf("%s: structured output %s (err %v)", id, a, err)
		}
	}

	before := len(f.asked)
	for _, bad := range []string{"https://registry.example/releases/run-ok", "https://registry.example/promotions"} {
		res := callGetPromotion(t, s, bad)
		if !res.IsError || !strings.Contains(resultText(res), RefPromotion.Shape()) {
			t.Errorf("bad URL %q: IsError=%v text=%q, want error naming %s", bad, res.IsError, resultText(res), RefPromotion.Shape())
		}
	}
	if len(f.asked) != before {
		t.Errorf("bad URL reached the registry")
	}
}
