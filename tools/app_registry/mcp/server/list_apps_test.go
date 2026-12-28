package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"

	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const listAppsTestToken = "tok-list-apps"

// newListAppsFixture seeds image, binary, firmware, missing and archived
// apps plus charts across several domains.
func newListAppsFixture(t *testing.T) (*discoveryFakeRegistry, *RegistryClient) {
	t.Helper()
	f, reg := newDiscoveryFakeRegistry(t)
	active, missing, archived := pb.AppStatus_APP_STATUS_ACTIVE, pb.AppStatus_APP_STATUS_MISSING, pb.AppStatus_APP_STATUS_ARCHIVED
	f.Apps = []*pb.App{
		{AppId: "la-api", Domain: "manmanv2", Name: "api", FullName: "manmanv2-api", AppType: "external-api", Status: active},
		{AppId: "la-cli", Domain: "manmanv2", Name: "cli", FullName: "manmanv2-cli", AppType: "cli", Status: active},
		{AppId: "la-ghost", Domain: "manmanv2", Name: "ghost", FullName: "manmanv2-ghost", AppType: "worker", Status: missing},
		{AppId: "la-legacy", Domain: "manmanv2", Name: "legacy", FullName: "manmanv2-legacy", AppType: "worker", Status: archived},
		{AppId: "la-fw", Domain: "leaflab", Name: "sensor", FullName: "leaflab-sensor", AppType: "firmware", Status: active},
	}
	f.Charts = []*pb.Chart{
		{ChartId: "lc-stack", Domain: "manmanv2", Name: "stack", FullName: "manmanv2-stack", Status: active},
		{ChartId: "lc-bot", Domain: "fcm", Name: "bot", FullName: "fcm-bot", Status: active},
		{ChartId: "lc-old", Domain: "fcm", Name: "old", FullName: "fcm-old", Status: archived},
	}
	return f, reg
}

// listAppsSession serves the real MCP server over authenticated HTTP.
func listAppsSession(t *testing.T, reg *RegistryClient) *mcp.ClientSession {
	t.Helper()
	confirmer, err := confirm.New([]byte(strings.Repeat("k", confirm.MinKeyLen)), confirm.MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(reg, testUIBase, confirmer, sdktrace.NewTracerProvider().Tracer("test"),
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	ts := httptest.NewServer(NewHandler(mcpobs.NewStreamableHandler(srv),
		fakeVerifier{listAppsTestToken: {Subject: "list-apps-user"}, "tok-denied": {Subject: "denied"}},
		"https://issuer.example", ""))
	t.Cleanup(ts.Close)
	s, err := connectHTTP(ts.URL, listAppsTestToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// callListCatalog returns the decoded output, or the tool error text.
func callListCatalog(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (listCatalogOut, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s(%v): %v", tool, args, err)
	}
	if res.IsError {
		return listCatalogOut{}, resultText(res)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out listCatalogOut
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out, ""
}

func listAppsNames(entries []catalogEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}
	slices.Sort(out)
	return out
}

func TestListAppsEntriesAndKinds(t *testing.T) {
	f, reg := newListAppsFixture(t)
	s := listAppsSession(t, reg)
	out, errText := callListCatalog(t, s, ListAppsToolName, map[string]any{})
	if errText != "" {
		t.Fatal(errText)
	}
	if out.More || out.NextCursor != "" {
		t.Fatalf("unexpected paging %+v", out.PageInfo)
	}
	want := map[string]catalogEntry{
		"manmanv2-api":   {Domain: "manmanv2", Name: "manmanv2-api", Kind: "image", Status: "active"},
		"manmanv2-cli":   {Domain: "manmanv2", Name: "manmanv2-cli", Kind: "binary", Status: "active"},
		"manmanv2-ghost": {Domain: "manmanv2", Name: "manmanv2-ghost", Kind: "image", Status: "missing"},
		"leaflab-sensor": {Domain: "leaflab", Name: "leaflab-sensor", Kind: "firmware", Status: "active"},
	}
	if len(out.Entries) != len(want) {
		t.Fatalf("got %d entries %+v, want %d", len(out.Entries), out.Entries, len(want))
	}
	for _, e := range out.Entries {
		if want[e.Name] != e {
			t.Errorf("entry %+v, want %+v", e, want[e.Name])
		}
	}
	for _, c := range f.Calls() {
		if c.Auth != "Bearer "+listAppsTestToken || !strings.HasPrefix(c.Method, "List") {
			t.Errorf("call %s with %q: want only List reads under the caller's token", c.Method, c.Auth)
		}
	}
}

func TestListAppsDomainFilterAndArchived(t *testing.T) {
	_, reg := newListAppsFixture(t)
	s := listAppsSession(t, reg)
	for _, tc := range []struct {
		tool string
		args map[string]any
		want []string
	}{
		{ListAppsToolName, map[string]any{"domain": "manmanv2"}, []string{"manmanv2-api", "manmanv2-cli", "manmanv2-ghost"}},
		{ListAppsToolName, map[string]any{"domain": "manmanv2", "include_archived": true},
			[]string{"manmanv2-api", "manmanv2-cli", "manmanv2-ghost", "manmanv2-legacy"}},
		{ListAppsToolName, map[string]any{"domain": "leaflab"}, []string{"leaflab-sensor"}},
		// A domain that only has charts is known: empty, not an error.
		{ListAppsToolName, map[string]any{"domain": "fcm"}, nil},
		{ListChartsToolName, map[string]any{}, []string{"fcm-bot", "manmanv2-stack"}},
		{ListChartsToolName, map[string]any{"domain": "fcm", "include_archived": true}, []string{"fcm-bot", "fcm-old"}},
		{ListChartsToolName, map[string]any{"domain": "leaflab"}, nil},
	} {
		out, errText := callListCatalog(t, s, tc.tool, tc.args)
		if errText != "" {
			t.Fatalf("%s %v: %s", tc.tool, tc.args, errText)
		}
		if got := listAppsNames(out.Entries); !slices.Equal(got, tc.want) {
			t.Errorf("%s %v: got %v, want %v", tc.tool, tc.args, got, tc.want)
		}
		for _, e := range out.Entries {
			if tc.tool == ListChartsToolName && e.Kind != "chart" {
				t.Errorf("chart %s kind %q, want chart", e.Name, e.Kind)
			}
			if d, ok := tc.args["domain"]; ok && e.Domain != d {
				t.Errorf("%s: entry %s in domain %s, want %s", tc.tool, e.Name, e.Domain, d)
			}
		}
	}
}

func TestListAppsUnknownDomainListsValid(t *testing.T) {
	_, reg := newListAppsFixture(t)
	s := listAppsSession(t, reg)
	for _, tool := range []string{ListAppsToolName, ListChartsToolName} {
		_, errText := callListCatalog(t, s, tool, map[string]any{"domain": "nope"})
		if errText == "" {
			t.Fatalf("%s: unknown domain returned no error", tool)
		}
		for _, v := range []string{"nope", "fcm", "leaflab", "manmanv2"} {
			if !strings.Contains(errText, v) {
				t.Errorf("%s: error %q should mention %q", tool, errText, v)
			}
		}
	}
}

func TestListAppsPaginationExactlyOnce(t *testing.T) {
	f, reg := newListAppsFixture(t)
	const n = 2*MCPPageSize + 7
	for i := range n {
		f.Apps = append(f.Apps, &pb.App{AppId: fmt.Sprintf("bulk-%03d", i), Domain: "bulk", Name: fmt.Sprintf("a%03d", i),
			FullName: fmt.Sprintf("bulk-a%03d", i), AppType: "worker", Status: pb.AppStatus_APP_STATUS_ACTIVE})
	}
	f.PageCap = 7 // registry pages never line up with MCP pages
	s := listAppsSession(t, reg)

	seen := map[string]int{}
	cursor, pages := "", 0
	for {
		args := map[string]any{"domain": "bulk"}
		if cursor != "" {
			args["cursor"] = cursor
		}
		out, errText := callListCatalog(t, s, ListAppsToolName, args)
		if errText != "" {
			t.Fatal(errText)
		}
		pages++
		if len(out.Entries) > MCPPageSize {
			t.Fatalf("page of %d entries exceeds %d", len(out.Entries), MCPPageSize)
		}
		for _, e := range out.Entries {
			seen[e.Name]++
		}
		if out.More != (out.NextCursor != "") {
			t.Fatalf("more=%v with next_cursor %q", out.More, out.NextCursor)
		}
		if !out.More {
			break
		}
		if pages == 1 {
			// A list_apps cursor is refused by list_charts and under another domain.
			if _, e := callListCatalog(t, s, ListChartsToolName, map[string]any{"domain": "bulk", "cursor": out.NextCursor}); !strings.Contains(e, "invalid cursor") {
				t.Errorf("list_charts accepted a list_apps cursor: %q", e)
			}
			if _, e := callListCatalog(t, s, ListAppsToolName, map[string]any{"domain": "manmanv2", "cursor": out.NextCursor}); !strings.Contains(e, "invalid cursor") {
				t.Errorf("list_apps accepted a cursor under a changed domain: %q", e)
			}
			if _, e := callListCatalog(t, s, ListAppsToolName, map[string]any{"domain": "bulk", "include_archived": true, "cursor": out.NextCursor}); !strings.Contains(e, "invalid cursor") {
				t.Errorf("list_apps accepted a cursor under a changed include_archived: %q", e)
			}
		}
		cursor = out.NextCursor
	}
	if pages != 3 || len(seen) != n {
		t.Fatalf("got %d pages and %d distinct entries, want 3 and %d", pages, len(seen), n)
	}
	for name, c := range seen {
		if c != 1 {
			t.Errorf("%s returned %d times", name, c)
		}
	}
}

func TestListAppsRegistryDenialPropagates(t *testing.T) {
	f, reg := newListAppsFixture(t)
	f.Denied[listAppsTestToken] = true
	s := listAppsSession(t, reg)
	for _, tool := range []string{ListAppsToolName, ListChartsToolName} {
		if _, errText := callListCatalog(t, s, tool, map[string]any{}); !strings.Contains(errText, "PermissionDenied") {
			t.Errorf("%s: got %q, want the registry's PermissionDenied", tool, errText)
		}
	}
}

func TestListAppsToolsAreReadOnly(t *testing.T) {
	_, reg := newListAppsFixture(t)
	s := listAppsSession(t, reg)
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range res.Tools {
		if tool.Name == ListAppsToolName || tool.Name == ListChartsToolName {
			found++
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s is not annotated read-only", tool.Name)
			}
		}
	}
	if found != 2 {
		t.Fatalf("found %d of list_apps/list_charts in the tool listing", found)
	}
}

// listAppsRollbackRecorder answers dry-run Rollback for any target and
// records what it was asked for.
type listAppsRollbackRecorder struct {
	pb.PromotionRegistryClient
	mu   sync.Mutex
	reqs []*pb.RollbackRequest
}

func (r *listAppsRollbackRecorder) Rollback(_ context.Context, in *pb.RollbackRequest, _ ...grpc.CallOption) (*pb.RollbackResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, in)
	return &pb.RollbackResponse{DryRun: true,
		Superseded: &pb.Promotion{PromotionId: "cur-" + in.GetOwnerFullName(), Version: "v2"},
		Promotion:  &pb.Promotion{PromotionId: "prev-" + in.GetOwnerFullName(), Version: "v1"}}, nil
}

// An entry's name+kind, passed to rollback's preview, names that same target.
func TestListAppsEntriesRoundTripToRollback(t *testing.T) {
	_, reg := newListAppsFixture(t)
	rec := &listAppsRollbackRecorder{PromotionRegistryClient: reg.Promotion}
	reg.Promotion = rec
	s := listAppsSession(t, reg)
	apps, _ := callListCatalog(t, s, ListAppsToolName, map[string]any{})
	charts, _ := callListCatalog(t, s, ListChartsToolName, map[string]any{})
	entries := append(apps.Entries, charts.Entries...)
	if len(entries) == 0 {
		t.Fatal("no entries")
	}
	for i, e := range entries {
		out, errText := callRollbackTool(t, s, map[string]any{"owner_full_name": e.Name, "kind": e.Kind,
			"environment": "staging", "reason": "test", "idempotency_key": "k-" + e.Name})
		if errText != "" || out.Pending == nil {
			t.Fatalf("rollback preview of %+v: %q %+v", e, errText, out)
		}
		if got := out.Pending.Preview.Target; got.OwnerFullName != e.Name || got.Kind != e.Kind {
			t.Errorf("preview target %+v, want %s/%s", got, e.Name, e.Kind)
		}
		req := rec.reqs[i]
		if !req.GetDryRun() || req.GetOwnerFullName() != e.Name || kindName(req.GetKind()) != e.Kind {
			t.Errorf("registry Rollback %+v, want dry-run of %s/%s", req, e.Name, e.Kind)
		}
	}
}

// An entry's name, passed to trigger_release's preview, resolves that target.
func TestListAppsEntriesRoundTripToTriggerRelease(t *testing.T) {
	_, reg := newListAppsFixture(t)
	s := listAppsSession(t, reg)
	apps, _ := callListCatalog(t, s, ListAppsToolName, map[string]any{})
	charts, _ := callListCatalog(t, s, ListChartsToolName, map[string]any{})
	check := func(e catalogEntry, args map[string]any) {
		t.Helper()
		args["idempotency_key"] = "k-" + e.Name
		p := previewTrigger(t, s, args)
		var names []string
		for _, tg := range p.Preview.Targets {
			names = append(names, tg.OwnerFullName)
		}
		if !slices.Contains(names, e.Name) {
			t.Errorf("trigger_release preview for %s resolved %v", e.Name, names)
		}
	}
	n := 0
	for _, e := range apps.Entries {
		// Only ACTIVE apps are releasable; missing ones are listed for triage.
		if e.Status != "active" {
			continue
		}
		check(e, map[string]any{"apps": []string{e.Name}})
		n++
	}
	for _, e := range charts.Entries {
		check(e, map[string]any{"charts": []string{e.Name}})
		n++
	}
	if n == 0 {
		t.Fatal("no releasable entries")
	}
}
