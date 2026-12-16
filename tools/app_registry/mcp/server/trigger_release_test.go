package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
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
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/releasescope"
)

const trigUIBase = "https://registry.example/"

// trigAppBackend serves a fixed catalog for ListApps/ListCharts.
type trigAppBackend struct {
	pb.UnimplementedAppRegistryServer
}

func trigApp(domain, name, appType string, st pb.AppStatus) *pb.App {
	return &pb.App{Domain: domain, Name: name, FullName: domain + "-" + name, AppType: appType, Status: st}
}

func trigChart(domain, name string, st pb.AppStatus) *pb.Chart {
	return &pb.Chart{Domain: domain, Name: name, FullName: domain + "-" + name, Status: st}
}

const (
	trigActive   = pb.AppStatus_APP_STATUS_ACTIVE
	trigArchived = pb.AppStatus_APP_STATUS_ARCHIVED
)

func (*trigAppBackend) ListApps(context.Context, *pb.ListAppsRequest) (*pb.ListAppsResponse, error) {
	return &pb.ListAppsResponse{Apps: []*pb.App{
		trigApp("demo", "api", "external-api", trigActive),
		trigApp("demo", "cli", "cli", trigActive),
		trigApp("demo", "old", "worker", trigArchived),
		trigApp("other", "worker", "worker", trigActive),
	}}, nil
}

func (*trigAppBackend) ListCharts(context.Context, *pb.ListChartsRequest) (*pb.ListChartsResponse, error) {
	return &pb.ListChartsResponse{Charts: []*pb.Chart{
		trigChart("demo", "stack", trigActive),
		trigChart("other", "stack", trigActive),
	}}, nil
}

// trigReleaseBackend dedups TriggerRelease on idempotency_key like the
// registry does, and refuses unkeyed-or-new triggers touching an in-flight
// owner with FailedPrecondition.
type trigReleaseBackend struct {
	pb.UnimplementedReleaseRegistryServer
	mu       sync.Mutex
	byKey    map[string]string
	inflight map[string]bool
	reqs     []*pb.TriggerReleaseRequest
	auths    []string
	runs     int
}

func (f *trigReleaseBackend) TriggerRelease(ctx context.Context, in *pb.TriggerReleaseRequest) (*pb.TriggerReleaseResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, in)
	f.auths = append(f.auths, strings.Join(md.Get("authorization"), ","))
	if in.IdempotencyKey != nil {
		if id, ok := f.byKey[in.GetIdempotencyKey()]; ok {
			return &pb.TriggerReleaseResponse{ReleaseRunId: id}, nil
		}
	}
	for _, t := range in.GetTargets() {
		if f.inflight[t.GetOwnerFullName()] {
			return nil, status.Errorf(codes.FailedPrecondition, "target %s has a release in progress", t.GetOwnerFullName())
		}
	}
	f.runs++
	id := fmt.Sprintf("run-%d", f.runs)
	if in.IdempotencyKey != nil {
		f.byKey[in.GetIdempotencyKey()] = id
	}
	return &pb.TriggerReleaseResponse{ReleaseRunId: id}, nil
}

func (f *trigReleaseBackend) snapshot() (reqs []*pb.TriggerReleaseRequest, auths []string, runs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.TriggerReleaseRequest(nil), f.reqs...), append([]string(nil), f.auths...), f.runs
}

type trigHarness struct {
	rel *trigReleaseBackend
	reg *RegistryClient
	srv *mcp.Server
	url string
}

// newTrigHarness serves fake app/release registries over bufconn behind the
// strict user-token dial option, and the MCP server over authenticated HTTP.
func newTrigHarness(t *testing.T) *trigHarness {
	t.Helper()
	rel := &trigReleaseBackend{byKey: map[string]string{}, inflight: map[string]bool{}}
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterAppRegistryServer(gs, &trigAppBackend{})
	pb.RegisterReleaseRegistryServer(gs, rel)
	go gs.Serve(lis)
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	reg := &RegistryClient{App: pb.NewAppRegistryClient(conn), Release: pb.NewReleaseRegistryClient(conn)}
	confirmer, err := confirm.New(bytes.Repeat([]byte("k"), confirm.MinKeyLen), confirm.MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	tp := sdktrace.NewTracerProvider()
	srv := NewServer(reg, trigUIBase, confirmer, tp.Tracer("test"), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(NewHandler(mh, fakeVerifier{
		"tok-alice": {Subject: "alice"},
		"tok-bob":   {Subject: "bob"},
	}, "https://issuer.example", ""))
	t.Cleanup(ts.Close)
	return &trigHarness{rel: rel, reg: reg, srv: srv, url: ts.URL}
}

func (h *trigHarness) session(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	s, err := connectHTTP(h.url, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// callTrigger returns the decoded outcome, or the tool error text.
func callTrigger(t *testing.T, s *mcp.ClientSession, args map[string]any) (triggerReleaseOut, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: TriggerReleaseToolName, Arguments: args})
	if err != nil {
		return triggerReleaseOut{}, err.Error()
	}
	if res.IsError {
		return triggerReleaseOut{}, resultText(res)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out triggerReleaseOut
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out, ""
}

// previewTrigger calls without a token and returns the pending preview.
func previewTrigger(t *testing.T, s *mcp.ClientSession, args map[string]any) *confirm.Pending[triggerReleasePreview] {
	t.Helper()
	out, errText := callTrigger(t, s, args)
	if errText != "" || out.Pending == nil || out.Result != nil {
		t.Fatalf("preview %v: err=%q out=%+v", args, errText, out)
	}
	if out.Pending.ConfirmationToken == "" {
		t.Fatalf("preview %v: no confirmation token", args)
	}
	return out.Pending
}

func withTrigToken(args map[string]any, tok string) map[string]any {
	out := map[string]any{confirm.TokenField: tok}
	for k, v := range args {
		out[k] = v
	}
	return out
}

func trigWantTargets(t *testing.T, reg *RegistryClient, selections []string) []*pb.ReleaseTargetInput {
	t.Helper()
	want, err := releasescope.ResolveSelections(grpcauth.WithUserToken(context.Background(), "tok-alice"), reg.App, selections)
	if err != nil {
		t.Fatal(err)
	}
	return want
}

// The preview is exactly the shared picker resolver's output, at the default
// version selection, and writes nothing.
func TestTriggerReleasePreviewMatchesSharedResolver(t *testing.T) {
	h := newTrigHarness(t)
	s := h.session(t, "tok-alice")
	for _, tc := range []struct {
		name       string
		args       map[string]any
		selections []string
	}{
		{"domain", map[string]any{"domain": "demo", "idempotency_key": "k"}, []string{"domain:demo"}},
		{"selection", map[string]any{"apps": []string{"demo-api", "other-worker"}, "charts": []string{"other-stack"}, "idempotency_key": "k"},
			[]string{"app:demo-api", "app:other-worker", "chart:other-stack"}},
	} {
		p := previewTrigger(t, s, tc.args)
		want := previewTargets(trigWantTargets(t, h.reg, tc.selections))
		if len(want) == 0 || !reflect.DeepEqual(p.Preview.Targets, want) {
			t.Errorf("%s: preview %+v, want resolver output %+v", tc.name, p.Preview.Targets, want)
		}
		for _, tg := range p.Preview.Targets {
			if tg.VersionSelection != "" {
				t.Errorf("%s: %s version_selection %q, want default", tc.name, tg.OwnerFullName, tg.VersionSelection)
			}
			if tg.OwnerFullName == "demo-old" {
				t.Errorf("%s: archived app in preview", tc.name)
			}
		}
	}
	if reqs, _, _ := h.rel.snapshot(); len(reqs) != 0 {
		t.Fatalf("preview reached TriggerRelease %d times", len(reqs))
	}
}

// A confirmed call sends the resolved targets, scope, key and the caller's
// own bearer token, and returns the run id plus its UI URL.
func TestTriggerReleaseConfirmTriggersAsCaller(t *testing.T) {
	h := newTrigHarness(t)
	s := h.session(t, "tok-alice")
	args := map[string]any{"domain": "demo", "idempotency_key": "key-1"}
	p := previewTrigger(t, s, args)

	out, errText := callTrigger(t, s, withTrigToken(args, p.ConfirmationToken))
	if errText != "" || out.Result == nil || out.Pending != nil {
		t.Fatalf("confirm: err=%q out=%+v", errText, out)
	}
	want := triggerReleaseResult{ReleaseRunID: "run-1", URL: "https://registry.example/releases/run-1"}
	if *out.Result != want {
		t.Errorf("result %+v, want %+v", *out.Result, want)
	}
	reqs, auths, _ := h.rel.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("TriggerRelease called %d times, want 1", len(reqs))
	}
	got := reqs[0]
	if got.GetRequestedScope() != "demo" || got.GetIdempotencyKey() != "key-1" || got.IdempotencyKey == nil {
		t.Errorf("request scope=%q key=%v", got.GetRequestedScope(), got.IdempotencyKey)
	}
	if !reflect.DeepEqual(previewTargets(got.GetTargets()), p.Preview.Targets) {
		t.Errorf("triggered targets %+v differ from preview %+v", previewTargets(got.GetTargets()), p.Preview.Targets)
	}
	if auths[0] != "Bearer tok-alice" {
		t.Errorf("registry saw authorization %q, want caller's token", auths[0])
	}
}

// A token is refused, and nothing is triggered, when any argument or the
// caller differs from the previewed call.
func TestTriggerReleaseArgDriftRefused(t *testing.T) {
	h := newTrigHarness(t)
	s := h.session(t, "tok-alice")
	args := map[string]any{"domain": "demo", "idempotency_key": "key-1"}
	tok := previewTrigger(t, s, args).ConfirmationToken

	for name, drift := range map[string]map[string]any{
		"domain":   {"domain": "other", "idempotency_key": "key-1"},
		"key":      {"domain": "demo", "idempotency_key": "key-2"},
		"selector": {"apps": []string{"demo-api"}, "idempotency_key": "key-1"},
	} {
		if _, errText := callTrigger(t, s, withTrigToken(drift, tok)); !strings.Contains(errText, confirm.ErrArgsDiffer.Error()) {
			t.Errorf("%s drift: err %q, want %q", name, errText, confirm.ErrArgsDiffer)
		}
	}
	bob := h.session(t, "tok-bob")
	if _, errText := callTrigger(t, bob, withTrigToken(args, tok)); !strings.Contains(errText, confirm.ErrArgsDiffer.Error()) {
		t.Errorf("other caller: err %q, want %q", errText, confirm.ErrArgsDiffer)
	}
	if _, errText := callTrigger(t, s, withTrigToken(args, "garbage")); !strings.Contains(errText, confirm.ErrMalformed.Error()) {
		t.Errorf("bad token: err %q, want %q", errText, confirm.ErrMalformed)
	}
	if reqs, _, _ := h.rel.snapshot(); len(reqs) != 0 {
		t.Fatalf("refused confirmations reached TriggerRelease %d times", len(reqs))
	}
}

// Retrying a confirmed trigger with the same key, with the same token or a
// fresh preview, returns the original run and starts no second one.
func TestTriggerReleaseSameKeyRetryReturnsSameRun(t *testing.T) {
	h := newTrigHarness(t)
	s := h.session(t, "tok-alice")
	args := map[string]any{"apps": []string{"demo-api"}, "charts": []string{"demo-stack"}, "idempotency_key": "retry-key"}
	tok := previewTrigger(t, s, args).ConfirmationToken

	first, errText := callTrigger(t, s, withTrigToken(args, tok))
	if errText != "" || first.Result == nil {
		t.Fatalf("first confirm: %q", errText)
	}
	// The run's targets are now in flight; a keyed retry must still dedup.
	h.rel.mu.Lock()
	h.rel.inflight["demo-api"] = true
	h.rel.mu.Unlock()

	again, errText := callTrigger(t, s, withTrigToken(args, tok))
	if errText != "" || again.Result == nil || *again.Result != *first.Result {
		t.Fatalf("same-token retry: err=%q out=%+v, want %+v", errText, again.Result, first.Result)
	}
	fresh := previewTrigger(t, s, args).ConfirmationToken
	third, errText := callTrigger(t, s, withTrigToken(args, fresh))
	if errText != "" || third.Result == nil || *third.Result != *first.Result {
		t.Fatalf("fresh-preview retry: err=%q out=%+v, want %+v", errText, third.Result, first.Result)
	}
	if _, _, runs := h.rel.snapshot(); runs != 1 {
		t.Fatalf("%d release runs created, want 1", runs)
	}
}

// A new trigger that hits an in-flight release fails with ErrReleaseInFlight
// and starts nothing.
func TestTriggerReleaseInFlightConflictSurfaced(t *testing.T) {
	h := newTrigHarness(t)
	h.rel.inflight["demo-stack"] = true
	s := h.session(t, "tok-alice")
	args := map[string]any{"domain": "demo", "idempotency_key": "new-key"}
	tok := previewTrigger(t, s, args).ConfirmationToken

	out, errText := callTrigger(t, s, withTrigToken(args, tok))
	if !strings.Contains(errText, ErrReleaseInFlight.Error()) || !strings.Contains(errText, "demo-stack") {
		t.Errorf("in-flight: err %q, want %q naming demo-stack", errText, ErrReleaseInFlight)
	}
	if out.Result != nil {
		t.Errorf("in-flight: result %+v", out.Result)
	}
	if _, _, runs := h.rel.snapshot(); runs != 0 {
		t.Fatalf("%d release runs created on conflict", runs)
	}
}

// Without a bearer token on the tool call, neither preview nor confirm
// reaches the registry.
func TestTriggerReleaseWithoutBearerTokenRejected(t *testing.T) {
	h := newTrigHarness(t)
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := h.srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "v0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	for _, args := range []map[string]any{
		{"domain": "demo", "idempotency_key": "k"},
		{"domain": "demo", "idempotency_key": "k", confirm.TokenField: "x.y"},
	} {
		if _, errText := callTrigger(t, cs, args); !strings.Contains(errText, ErrNoBearerToken.Error()) {
			t.Errorf("%v: err %q, want %q", args, errText, ErrNoBearerToken)
		}
	}
	if reqs, _, _ := h.rel.snapshot(); len(reqs) != 0 {
		t.Fatalf("TriggerRelease reached %d times without a token", len(reqs))
	}
}

// Invalid selections are refused before any registry call.
func TestTriggerReleaseInvalidSelectionRefused(t *testing.T) {
	h := newTrigHarness(t)
	s := h.session(t, "tok-alice")
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no key":      {map[string]any{"domain": "demo"}, "idempotency_key"},
		"blank key":   {map[string]any{"domain": "demo", "idempotency_key": " "}, "idempotency_key is required"},
		"both":        {map[string]any{"domain": "demo", "apps": []string{"demo-api"}, "idempotency_key": "k"}, "not both"},
		"neither":     {map[string]any{"idempotency_key": "k"}, "set domain"},
		"blank apps":  {map[string]any{"apps": []string{" "}, "idempotency_key": "k"}, "set domain"},
		"unknown app": {map[string]any{"apps": []string{"nope"}, "idempotency_key": "k"}, `app "nope" not found`},
	} {
		if _, errText := callTrigger(t, s, tc.args); !strings.Contains(errText, tc.want) {
			t.Errorf("%s: err %q, want %q", name, errText, tc.want)
		}
	}
	if reqs, _, _ := h.rel.snapshot(); len(reqs) != 0 {
		t.Fatalf("invalid selections reached TriggerRelease %d times", len(reqs))
	}
}
