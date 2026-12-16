package server

import (
	"context"
	"encoding/json"
	"fmt"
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

// fakeFailureLogsClient serves GetReleaseFailureLogs from a fixed map; any
// other ReleaseRegistry method panics via the nil embed.
type fakeFailureLogsClient struct {
	pb.ReleaseRegistryClient
	mu    sync.Mutex
	runs  map[string]*pb.GetReleaseFailureLogsResponse
	asked []string
}

func (f *fakeFailureLogsClient) GetReleaseFailureLogs(_ context.Context, in *pb.GetReleaseFailureLogsRequest, _ ...grpc.CallOption) (*pb.GetReleaseFailureLogsResponse, error) {
	f.mu.Lock()
	f.asked = append(f.asked, in.GetReleaseRunId())
	f.mu.Unlock()
	if r, ok := f.runs[in.GetReleaseRunId()]; ok {
		return r, nil
	}
	return nil, status.Error(codes.NotFound, "release run not found")
}

func (f *fakeFailureLogsClient) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

const failureLogsGHURL = "https://github.com/whale-net/everything/actions/runs/777"

// failureLogsTail200 is a 200-line tail as the registry returns it.
func failureLogsTail200() string {
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+51)
	}
	return strings.Join(lines, "\n")
}

func failureLogsTarget(owner, errDetail string) *pb.FailureLogTarget {
	return &pb.FailureLogTarget{OwnerFullName: owner, Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, ErrorDetail: errDetail}
}

func failureLogsUnavailableRun(id string, r pb.FailureLogUnavailableReason, detail, errDetail string) *pb.GetReleaseFailureLogsResponse {
	return &pb.GetReleaseFailureLogsResponse{ReleaseRunId: id, Failures: []*pb.ReleaseFailureLog{{
		Targets:          []*pb.FailureLogTarget{failureLogsTarget("demo/web", errDetail)},
		GithubActionsUrl: failureLogsGHURL, UnavailableReason: r, UnavailableDetail: detail,
	}}}
}

func newFakeFailureLogsRegistry() (*RegistryClient, *fakeFailureLogsClient) {
	tail := failureLogsTail200()
	rel := &fakeFailureLogsClient{runs: map[string]*pb.GetReleaseFailureLogsResponse{
		// One failed build shared by two targets.
		"run-log": {ReleaseRunId: "run-log", Failures: []*pb.ReleaseFailureLog{{
			Targets: []*pb.FailureLogTarget{
				failureLogsTarget("demo/api", "build failed"),
				failureLogsTarget("demo/web", "build failed"),
			},
			GithubActionsUrl: failureLogsGHURL, FailingJobName: "build", FailingStepName: "bazel build", LogTail: tail,
		}}},
		"run-short": {ReleaseRunId: "run-short", Failures: []*pb.ReleaseFailureLog{{
			Targets:          []*pb.FailureLogTarget{failureLogsTarget("demo/api", "")},
			GithubActionsUrl: failureLogsGHURL, FailingJobName: "build", FailingStepName: "test", LogTail: "only\ntwo",
		}}},
		"run-expired": failureLogsUnavailableRun("run-expired",
			pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_LOGS_EXPIRED, "", ""),
		"run-never": {ReleaseRunId: "run-never", Failures: []*pb.ReleaseFailureLog{{
			Targets:           []*pb.FailureLogTarget{failureLogsTarget("demo/web", "")},
			UnavailableReason: pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_BUILD_NEVER_STARTED,
		}}},
		"run-unreachable": failureLogsUnavailableRun("run-unreachable",
			pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_GITHUB_UNREACHABLE, "rate limited", ""),
		"run-cred": failureLogsUnavailableRun("run-cred",
			pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_CREDENTIAL_MISSING_OR_EXPIRED, "", ""),
		"run-after": failureLogsUnavailableRun("run-after",
			pb.FailureLogUnavailableReason_FAILURE_LOG_UNAVAILABLE_REASON_FAILED_AFTER_BUILD,
			"see the target's error detail", "docker push: denied"),
		"run-clean": {ReleaseRunId: "run-clean"},
	}}
	return &RegistryClient{Release: rel}, rel
}

func TestReadFailureLogsPresentLogSharedAcrossTargets(t *testing.T) {
	reg, rel := newFakeFailureLogsRegistry()
	out, err := readFailureLogs(context.Background(), reg, testUIBase, "run-log")
	if err != nil {
		t.Fatal(err)
	}
	want := failureLogsOut{
		ReleaseRunID: "run-log", URL: "https://registry.example/releases/run-log",
		Failures: []failureLog{{
			Targets: []failureLogTarget{
				{OwnerFullName: "demo/api", Kind: "image", ErrorDetail: "build failed"},
				{OwnerFullName: "demo/web", Kind: "image", ErrorDetail: "build failed"},
			},
			GitHubActionsURL: failureLogsGHURL, FailingJobName: "build", FailingStepName: "bazel build",
			LogTail: failureLogsTail200(),
		}},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("run-log:\n got %+v\nwant %+v", out, want)
	}
	if n := strings.Count(out.Failures[0].LogTail, "\n") + 1; n != 200 {
		t.Errorf("log tail has %d lines, want 200", n)
	}
	if rel.calls() != 1 {
		t.Errorf("registry called %d times, want exactly 1", rel.calls())
	}

	short, err := readFailureLogs(context.Background(), reg, testUIBase, "run-short")
	if err != nil {
		t.Fatal(err)
	}
	if got := short.Failures[0]; got.LogTail != "only\ntwo" || got.Unavailable != nil {
		t.Errorf("short log = %+v, want whole log and no unavailable reason", got)
	}
}

func TestReadFailureLogsUnavailableReasons(t *testing.T) {
	reg, _ := newFakeFailureLogsRegistry()
	for _, tc := range []struct {
		id, reason, detail, errDetail, ghURL string
	}{
		{id: "run-expired", reason: "logs_expired", ghURL: failureLogsGHURL},
		{id: "run-never", reason: "build_never_started"},
		{id: "run-unreachable", reason: "github_unreachable", detail: "rate limited", ghURL: failureLogsGHURL},
		{id: "run-cred", reason: "credential_missing_or_expired", ghURL: failureLogsGHURL},
		{id: "run-after", reason: "failed_after_build", detail: "see the target's error detail",
			errDetail: "docker push: denied", ghURL: failureLogsGHURL},
	} {
		out, err := readFailureLogs(context.Background(), reg, testUIBase, tc.id)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if len(out.Failures) != 1 {
			t.Fatalf("%s: %d failures, want 1", tc.id, len(out.Failures))
		}
		f := out.Failures[0]
		if f.Unavailable == nil || f.Unavailable.Reason != tc.reason || f.Unavailable.Detail != tc.detail {
			t.Errorf("%s: unavailable = %+v, want reason %q detail %q", tc.id, f.Unavailable, tc.reason, tc.detail)
		}
		if f.GitHubActionsURL != tc.ghURL {
			t.Errorf("%s: github link = %q, want %q", tc.id, f.GitHubActionsURL, tc.ghURL)
		}
		if f.LogTail != "" || f.FailingJobName != "" || f.FailingStepName != "" {
			t.Errorf("%s: unavailable result carries log fields: %+v", tc.id, f)
		}
		if len(f.Targets) != 1 || f.Targets[0].ErrorDetail != tc.errDetail {
			t.Errorf("%s: targets = %+v, want error detail %q", tc.id, f.Targets, tc.errDetail)
		}
		if out.URL != "https://registry.example/releases/"+tc.id {
			t.Errorf("%s: url = %q", tc.id, out.URL)
		}
	}
}

func TestReadFailureLogsNoFailuresAndUnknownRun(t *testing.T) {
	reg, _ := newFakeFailureLogsRegistry()
	out, err := readFailureLogs(context.Background(), reg, testUIBase, "run-clean")
	if err != nil {
		t.Fatal(err)
	}
	// Failures is an empty list, not null, so callers can range it.
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"failures":[]`) {
		t.Errorf("clean run JSON = %s, want empty failures list", b)
	}
	if _, err := readFailureLogs(context.Background(), reg, testUIBase, "nope"); err == nil ||
		!strings.Contains(err.Error(), "GetReleaseFailureLogs") {
		t.Errorf("unknown id: err = %v", err)
	}
}

func callGetReleaseFailureLogs(t *testing.T, s *mcp.ClientSession, ref string) *mcp.CallToolResult {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{
		Name: GetReleaseFailureLogsToolName, Arguments: map[string]any{"release": ref},
	})
	if err != nil {
		t.Fatalf("get_release_failure_logs(%q): %v", ref, err)
	}
	return res
}

// Over the authenticated MCP transport, an id and its pasted UI URL yield
// identical output, and a bad URL is refused before any registry call.
func TestGetReleaseFailureLogsToolIDAndURLIdentical(t *testing.T) {
	reg, rel := newFakeFailureLogsRegistry()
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

	for _, id := range []string{"run-log", "run-after", "run-never", "run-clean"} {
		byID := callGetReleaseFailureLogs(t, s, id)
		byURL := callGetReleaseFailureLogs(t, s, "https://registry.example/releases/"+id)
		if byID.IsError || byURL.IsError {
			t.Fatalf("%s: tool error: id=%q url=%q", id, resultText(byID), resultText(byURL))
		}
		a, _ := json.Marshal(byID.StructuredContent)
		b, _ := json.Marshal(byURL.StructuredContent)
		if string(a) != string(b) {
			t.Errorf("%s: id and URL output differ:\n id  %s\n url %s", id, a, b)
		}
		var out failureLogsOut
		if err := json.Unmarshal(a, &out); err != nil || out.ReleaseRunID != id {
			t.Errorf("%s: structured output %s (err %v)", id, a, err)
		}
		direct, _ := readFailureLogs(context.Background(), reg, testUIBase, id)
		if !reflect.DeepEqual(out, direct) {
			t.Errorf("%s: tool output %+v differs from registry read %+v", id, out, direct)
		}
	}

	before := rel.calls()
	bad := callGetReleaseFailureLogs(t, s, "https://registry.example/promotions/p-1")
	if !bad.IsError || !strings.Contains(resultText(bad), RefReleaseRun.Shape()) {
		t.Errorf("bad URL: IsError=%v text=%q, want error naming %s", bad.IsError, resultText(bad), RefReleaseRun.Shape())
	}
	if rel.calls() != before {
		t.Errorf("bad URL reached the registry")
	}

	missing := callGetReleaseFailureLogs(t, s, "nope")
	if !missing.IsError || !strings.Contains(resultText(missing), "GetReleaseFailureLogs") {
		t.Errorf("unknown run: IsError=%v text=%q", missing.IsError, resultText(missing))
	}
}
