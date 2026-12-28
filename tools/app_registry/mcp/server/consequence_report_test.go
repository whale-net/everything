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
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/whale-net/everything/tools/app_registry/consequence"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// newFakeConsequenceRegistry extends the get_promotion fixtures with a
// rollback and a first promotion (no from_version).
func newFakeConsequenceRegistry() (*RegistryClient, *fakePromotionClient) {
	reg, f := newFakePromotionRegistry()
	rb := promoDetails("p-rollback", psActive, ocHealthy)
	rb.RequestEvent.Action = pb.PromotionAction_PROMOTION_ACTION_ROLLBACK
	rb.FromVersion, rb.ToVersion = "v2", "v1"
	f.promo["p-rollback"] = rb
	first := promoDetails("p-first", psActive, ocPending)
	first.FromVersion = ""
	f.promo["p-first"] = first
	return reg, f
}

// The report is consequence.Summarize over the get_promotion read, passed
// through unchanged, with exactly one registry read per report.
func TestReadConsequenceReportEqualsSummarize(t *testing.T) {
	reg, f := newFakeConsequenceRegistry()
	ctx := context.Background()

	for _, tc := range []struct {
		id, outcome, summary string
		rollback             bool
	}{
		{"p-healthy", consequence.OutcomeSyncedHealthy, "ghcr.io/demo/api: v1 -> v2 in prod", false},
		{"p-syncfail", consequence.OutcomeSyncFailed, "ghcr.io/demo/api: v1 -> v2 in prod", false},
		{"p-inflight", consequence.OutcomePending, "ghcr.io/demo/api: v1 -> v2 in prod", false},
		{"p-approval", consequence.OutcomePending, "ghcr.io/demo/api: v1 -> v2 in prod", false},
		{"p-failed", consequence.OutcomePending, "ghcr.io/demo/api: v1 -> v2 in prod", false},
		{"p-super", consequence.OutcomePending, "ghcr.io/demo/api: v1 -> v2 in prod", false},
		{"p-rollback", consequence.OutcomeSyncedHealthy, "ghcr.io/demo/api: v2 -> v1 in prod (rollback)", true},
		{"p-first", consequence.OutcomePending, "ghcr.io/demo/api: (none) -> v2 in prod", false},
	} {
		before := len(f.asked)
		got, err := ReadConsequenceReport(ctx, reg, testUIBase, tc.id)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if n := len(f.asked) - before; n != 1 {
			t.Errorf("%s: %d registry reads, want 1", tc.id, n)
		}

		r := consequence.Summarize(f.promo[tc.id])
		want := ConsequenceReport{
			PromotionID: tc.id, URL: "https://registry.example/promotions/" + tc.id,
			Summary: r.Summary, Artifact: r.Artifact, FromVersion: r.FromVersion, ToVersion: r.ToVersion,
			Environment: r.Environment, Outcome: r.OutcomeLabel, IsRollback: r.IsRollback,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.id, got, want)
		}
		if got.Outcome != tc.outcome || got.Summary != tc.summary || got.IsRollback != tc.rollback {
			t.Errorf("%s: outcome=%q summary=%q rollback=%v; want %q %q %v",
				tc.id, got.Outcome, got.Summary, got.IsRollback, tc.outcome, tc.summary, tc.rollback)
		}
	}

	if _, err := ReadConsequenceReport(ctx, reg, testUIBase, "nope"); err == nil || !strings.Contains(err.Error(), "GetPromotionDetails") {
		t.Errorf("unknown id: err = %v", err)
	}
}

// The report's from/to/environment agree with get_promotion's for the same id.
func TestConsequenceReportMatchesGetPromotion(t *testing.T) {
	reg, _ := newFakeConsequenceRegistry()
	ctx := context.Background()
	for _, id := range []string{"p-healthy", "p-syncfail", "p-rollback", "p-first"} {
		p, err := ReadPromotion(ctx, reg, testUIBase, id)
		if err != nil {
			t.Fatal(err)
		}
		c, err := ReadConsequenceReport(ctx, reg, testUIBase, id)
		if err != nil {
			t.Fatal(err)
		}
		if c.PromotionID != p.PromotionID || c.URL != p.URL || c.FromVersion != p.FromVersion ||
			c.ToVersion != p.ToVersion || c.Environment != p.EnvironmentKey || c.Artifact != p.Repository {
			t.Errorf("%s: consequence %+v disagrees with get_promotion %+v", id, c, p)
		}
	}
}

func callGetConsequenceReport(t *testing.T, s *mcp.ClientSession, ref string) *mcp.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{
		Name: GetConsequenceReportToolName, Arguments: map[string]any{"promotion": ref},
	})
	if err != nil {
		t.Fatalf("get_consequence_report(%q): %v", ref, err)
	}
	return res
}

// Over the authenticated MCP transport, an id and its pasted UI URL yield
// identical reports, and a bad URL is refused before any registry call.
func TestGetConsequenceReportToolIDAndURLIdentical(t *testing.T) {
	reg, f := newFakeConsequenceRegistry()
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

	for _, id := range []string{"p-healthy", "p-syncfail", "p-approval", "p-rollback"} {
		byID := callGetConsequenceReport(t, s, id)
		byURL := callGetConsequenceReport(t, s, "https://registry.example/promotions/"+id+"/?x=1")
		if byID.IsError || byURL.IsError {
			t.Fatalf("%s: tool error: id=%q url=%q", id, resultText(byID), resultText(byURL))
		}
		a, _ := json.Marshal(byID.StructuredContent)
		b, _ := json.Marshal(byURL.StructuredContent)
		if string(a) != string(b) {
			t.Errorf("%s: id and URL output differ:\n id  %s\n url %s", id, a, b)
		}
		var out ConsequenceReport
		if err := json.Unmarshal(a, &out); err != nil {
			t.Fatalf("%s: structured output %s: %v", id, a, err)
		}
		want, _ := ReadConsequenceReport(context.Background(), reg, testUIBase, id)
		if !reflect.DeepEqual(out, want) {
			t.Errorf("%s: tool output %+v, want %+v", id, out, want)
		}
	}

	before := len(f.asked)
	for _, bad := range []string{"https://registry.example/releases/run-ok", "https://registry.example/promotions"} {
		res := callGetConsequenceReport(t, s, bad)
		if !res.IsError || !strings.Contains(resultText(res), RefPromotion.Shape()) {
			t.Errorf("bad URL %q: IsError=%v text=%q, want error naming %s", bad, res.IsError, resultText(res), RefPromotion.Shape())
		}
	}
	if len(f.asked) != before {
		t.Errorf("bad URL reached the registry")
	}
}

// A chart promotion has no artifact repository: the report names the chart
// (looked up by chart_id) instead of returning a blank artifact.
func TestReadConsequenceReportNamesChartPromotion(t *testing.T) {
	reg, f := newFakeConsequenceRegistry()
	chart := promoDetails("p-chart", psActive, ocPending)
	chart.Promotion.Repository, chart.Promotion.AppId, chart.Promotion.ChartId = "", "", "chart-ar"
	chart.FromVersion, chart.ToVersion = "v0.6.30", "v0.6.31"
	f.promo["p-chart"] = chart
	orphan := promoDetails("p-orphan", psActive, ocPending)
	orphan.Promotion.Repository, orphan.Promotion.AppId, orphan.Promotion.ChartId = "", "", "chart-gone"
	f.promo["p-orphan"] = orphan
	reg.App = &rollbackFakeApps{charts: [][]*pb.Chart{
		{{ChartId: "chart-other", FullName: "demo-other"}},
		{{ChartId: "chart-ar", FullName: "app-registry-app-registry"}},
	}}

	got, err := ReadConsequenceReport(context.Background(), reg, testUIBase, "p-chart")
	if err != nil {
		t.Fatal(err)
	}
	if got.Artifact != "app-registry-app-registry" || got.Summary != "app-registry-app-registry: v0.6.30 -> v0.6.31 in prod" {
		t.Errorf("artifact=%q summary=%q", got.Artifact, got.Summary)
	}

	// An unresolvable chart still renders, named by its id.
	got, err = ReadConsequenceReport(context.Background(), reg, testUIBase, "p-orphan")
	if err != nil {
		t.Fatal(err)
	}
	if got.Artifact != "chart-gone" {
		t.Errorf("orphan artifact = %q, want chart-gone", got.Artifact)
	}
}
