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

	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// fakeReleaseClient serves GetRelease from a fixed map. Any other
// ReleaseRegistry method (e.g. TriggerRelease) panics via the nil embed.
type fakeReleaseClient struct {
	pb.ReleaseRegistryClient
	mu    sync.Mutex
	runs  map[string]*pb.GetReleaseResponse
	asked []string
}

func (f *fakeReleaseClient) GetRelease(_ context.Context, in *pb.GetReleaseRequest, _ ...grpc.CallOption) (*pb.GetReleaseResponse, error) {
	f.mu.Lock()
	f.asked = append(f.asked, in.GetReleaseRunId())
	f.mu.Unlock()
	if r, ok := f.runs[in.GetReleaseRunId()]; ok {
		return r, nil
	}
	return nil, status.Error(codes.NotFound, "release run not found")
}

// fakeArtifactClient serves GetBuild only; other methods panic.
type fakeArtifactClient struct {
	pb.ArtifactRegistryClient
	builds map[string]*pb.Build
}

func (f *fakeArtifactClient) GetBuild(_ context.Context, in *pb.GetBuildRequest, _ ...grpc.CallOption) (*pb.GetBuildResponse, error) {
	if b, ok := f.builds[in.GetBuildId()]; ok {
		return &pb.GetBuildResponse{Build: b}, nil
	}
	return nil, status.Error(codes.NotFound, "build not found")
}

const testUIBase = "https://registry.example/"

func target(owner string, st pb.ReleaseRunTargetState, buildID, artifactID, errDetail string) *pb.ReleaseRunTarget {
	return &pb.ReleaseRunTarget{
		OwnerFullName: owner, Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, State: st,
		StateChangedAt: 1700000000, BuildId: buildID, ArtifactId: artifactID, ErrorDetail: errDetail,
	}
}

const (
	stSucceeded = pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_SUCCEEDED
	stFailed    = pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_FAILED
	stBuilding  = pb.ReleaseRunTargetState_RELEASE_RUN_TARGET_STATE_BUILDING
)

func newFakeRegistry() (*RegistryClient, *fakeReleaseClient) {
	rel := &fakeReleaseClient{runs: map[string]*pb.GetReleaseResponse{
		"run-ok": {ReleaseRunId: "run-ok", TriggeredBy: "alice", RequestedScope: "all", TemporalWorkflowId: "wf-1",
			Targets: []*pb.ReleaseRunTarget{
				target("demo/api", stSucceeded, "b1", "art-api", ""),
				// Pinned digest, no new build, still promotable.
				target("demo/pinned", stSucceeded, "", "art-pinned", ""),
				// Pinned digest the target does not own: nothing to promote.
				target("demo/pinned-foreign", stSucceeded, "", "", ""),
			}},
		"run-failed": {ReleaseRunId: "run-failed", TriggeredBy: "bob",
			Targets: []*pb.ReleaseRunTarget{
				target("demo/api", stSucceeded, "b1", "art-api", ""),
				target("demo/web", stFailed, "b2", "", "docker push: denied"),
			}},
		"run-live": {ReleaseRunId: "run-live",
			Targets: []*pb.ReleaseRunTarget{
				target("demo/api", stSucceeded, "b1", "art-api", ""),
				target("demo/web", stBuilding, "b2", "", ""),
			}},
		"run-empty": {ReleaseRunId: "run-empty"},
	}}
	art := &fakeArtifactClient{builds: map[string]*pb.Build{
		"b1": {GitSha: "abc123", WorkflowRunId: "555"},
		"b2": {GitSha: "def456", WorkflowRunId: "666"},
	}}
	return &RegistryClient{Release: rel, Artifact: art}, rel
}

func TestReadRelease(t *testing.T) {
	reg, _ := newFakeRegistry()
	ctx := context.Background()

	ok, err := readRelease(ctx, reg, testUIBase, "run-ok")
	if err != nil {
		t.Fatal(err)
	}
	want := releaseOut{
		ReleaseRunID: "run-ok", URL: "https://registry.example/releases/run-ok",
		TriggeredBy: "alice", RequestedScope: "all", TemporalWorkflowID: "wf-1", Terminal: true,
		Targets: []releaseTarget{
			{OwnerFullName: "demo/api", Kind: "image", State: "succeeded", StateChangedAt: 1700000000,
				BuildID: "b1", BuildURL: "https://registry.example/builds/555", GitSha: "abc123",
				CommitURL: commitURLPrefix + "abc123", ArtifactID: "art-api"},
			{OwnerFullName: "demo/pinned", Kind: "image", State: "succeeded", StateChangedAt: 1700000000,
				ArtifactID: "art-pinned"},
			{OwnerFullName: "demo/pinned-foreign", Kind: "image", State: "succeeded", StateChangedAt: 1700000000,
				NothingNewToPromote: true},
		},
	}
	if !reflect.DeepEqual(ok, want) {
		t.Errorf("run-ok:\n got %+v\nwant %+v", ok, want)
	}

	for _, tc := range []struct {
		id       string
		terminal bool
	}{
		{"run-ok", true},
		{"run-failed", true},
		{"run-live", false},
		{"run-empty", false},
	} {
		out, err := readRelease(ctx, reg, testUIBase, tc.id)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if out.Terminal != tc.terminal {
			t.Errorf("%s: terminal = %v, want %v", tc.id, out.Terminal, tc.terminal)
		}
	}

	failed, _ := readRelease(ctx, reg, testUIBase, "run-failed")
	web := failed.Targets[1]
	if web.State != "failed" || web.ErrorDetail != "docker push: denied" || web.ArtifactID != "" ||
		web.NothingNewToPromote || web.CommitURL != commitURLPrefix+"def456" ||
		web.BuildURL != "https://registry.example/builds/666" {
		t.Errorf("failed target = %+v", web)
	}

	if _, err := readRelease(ctx, reg, testUIBase, "nope"); err == nil || !strings.Contains(err.Error(), "GetRelease") {
		t.Errorf("unknown id: err = %v", err)
	}
}

func TestResolveRef(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		kind     RefKind
		wantErr  bool
	}{
		{in: "run-ok", want: "run-ok"},
		{in: "  run-ok ", want: "run-ok"},
		{in: "https://registry.example/releases/run-ok", want: "run-ok"},
		{in: "http://localhost:8080/releases/run-ok/?tab=x#t", want: "run-ok"},
		{in: "https://registry.example/promotions/p-1", want: "p-1", kind: RefPromotion},
		{in: "https://registry.example/promotions/p-1", kind: RefReleaseRun, wantErr: true},
		{in: "https://registry.example/releases/run-ok", kind: RefPromotion, wantErr: true},
		{in: "https://registry.example/releases/trigger", wantErr: true},
		{in: "https://registry.example/releases", wantErr: true},
		{in: "https://registry.example/releases/a/b", wantErr: true},
		{in: "ftp://registry.example/releases/run-ok", wantErr: true},
		{in: "releases/run-ok", wantErr: true},
		{in: "", wantErr: true},
	} {
		got, err := ResolveRef(tc.in, tc.kind)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ResolveRef(%q, %d) = %q, want error", tc.in, tc.kind, got)
			} else if !strings.Contains(err.Error(), tc.kind.Shape()) {
				t.Errorf("ResolveRef(%q) error %q does not name accepted shape %q", tc.in, err, tc.kind.Shape())
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ResolveRef(%q, %d) = %q, %v; want %q", tc.in, tc.kind, got, err, tc.want)
		}
	}
}

func callGetRelease(t *testing.T, s *mcp.ClientSession, ref string) *mcp.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{
		Name: GetReleaseToolName, Arguments: map[string]any{"release": ref},
	})
	if err != nil {
		t.Fatalf("get_release(%q): %v", ref, err)
	}
	return res
}

func resultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// Over the authenticated MCP transport, an id and its pasted UI URL yield
// identical output, and a bad URL is refused before any registry call.
func TestGetReleaseToolIDAndURLIdentical(t *testing.T) {
	reg, rel := newFakeRegistry()
	tp := sdktrace.NewTracerProvider()
	confirmer, err := confirm.New([]byte(strings.Repeat("k", confirm.MinKeyLen)), confirm.MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(reg, testUIBase, confirmer, tp.Tracer("test"), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(NewHandler(mh, fakeVerifier{"tok": {Subject: "alice"}}, "https://issuer.example", ""))
	defer ts.Close()
	s, err := connectHTTP(ts.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for _, id := range []string{"run-ok", "run-failed", "run-live"} {
		byID := callGetRelease(t, s, id)
		byURL := callGetRelease(t, s, "https://registry.example/releases/"+id)
		if byID.IsError || byURL.IsError {
			t.Fatalf("%s: tool error: id=%q url=%q", id, resultText(byID), resultText(byURL))
		}
		a, _ := json.Marshal(byID.StructuredContent)
		b, _ := json.Marshal(byURL.StructuredContent)
		if string(a) != string(b) {
			t.Errorf("%s: id and URL output differ:\n id  %s\n url %s", id, a, b)
		}
		var out releaseOut
		if err := json.Unmarshal(a, &out); err != nil || out.ReleaseRunID != id {
			t.Errorf("%s: structured output %s (err %v)", id, a, err)
		}
	}

	before := len(rel.asked)
	bad := callGetRelease(t, s, "https://registry.example/promotions/p-1")
	if !bad.IsError || !strings.Contains(resultText(bad), RefReleaseRun.Shape()) {
		t.Errorf("bad URL: IsError=%v text=%q, want error naming %s", bad.IsError, resultText(bad), RefReleaseRun.Shape())
	}
	if len(rel.asked) != before {
		t.Errorf("bad URL reached the registry")
	}
}
