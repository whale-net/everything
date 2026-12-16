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
)

// fakePromotionRegistry mirrors the order of checks in the registry's
// Promote handler: promoter role, reason above dev, VIA_CHART override,
// dry_run, then idempotency-keyed write.
type fakePromotionRegistry struct {
	pb.UnimplementedPromotionRegistryServer
	pb.UnimplementedArtifactRegistryServer

	mu        sync.Mutex
	artifacts map[string]*pb.Artifact
	// promoters maps a bearer token to the environments it may promote into.
	promoters map[string]map[string]bool
	byKey     map[string]*pb.PromoteResponse
	current   map[string]*pb.Promotion // env/repository -> current promotion
	requests  []*pb.PromoteRequest
	writes    int
}

func newFakePromotionRegistry() *fakePromotionRegistry {
	return &fakePromotionRegistry{
		artifacts: map[string]*pb.Artifact{
			"art-api": {ArtifactId: "art-api", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, Repository: "ghcr.io/demo/api",
				Version: "v1.2.0", Digest: "sha256:api", Promotability: pb.Promotability_PROMOTABILITY_PROMOTABLE},
			"art-chart-img": {ArtifactId: "art-chart-img", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE, Repository: "ghcr.io/demo/worker",
				Version: "v0.4.0", Digest: "sha256:worker", Promotability: pb.Promotability_PROMOTABILITY_VIA_CHART},
		},
		promoters: map[string]map[string]bool{
			"tok-alice":  {"dev": true, "staging": true, "prod": true},
			"tok-viewer": {},
		},
		byKey:   map[string]*pb.PromoteResponse{},
		current: map[string]*pb.Promotion{"staging/ghcr.io/demo/api": {PromotionId: "p-old", ArtifactId: "art-old", Version: "v1.1.0", Digest: "sha256:old", State: pb.PromotionState_PROMOTION_STATE_ACTIVE}},
	}
}

func (f *fakePromotionRegistry) GetArtifact(_ context.Context, in *pb.GetArtifactRequest) (*pb.GetArtifactResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.artifacts[in.GetArtifactId()]; ok {
		return &pb.GetArtifactResponse{Artifact: a}, nil
	}
	return nil, status.Error(codes.NotFound, "artifact not found")
}

func (f *fakePromotionRegistry) Promote(ctx context.Context, in *pb.PromoteRequest) (*pb.PromoteResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	token := strings.TrimPrefix(strings.Join(md.Get("authorization"), ""), "Bearer ")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, in)
	if !f.promoters[token][in.GetEnvironmentKey()] {
		return nil, status.Errorf(codes.PermissionDenied, "promoter role required for environment %q", in.GetEnvironmentKey())
	}
	if in.GetReason() == "" && in.GetEnvironmentKey() != "dev" {
		return nil, status.Errorf(codes.InvalidArgument, "reason is required to promote to %q (rank 1)", in.GetEnvironmentKey())
	}
	art, ok := f.artifacts[in.GetArtifactId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "artifact not found")
	}
	if art.GetPromotability() == pb.Promotability_PROMOTABILITY_VIA_CHART && !in.GetAllowOverride() {
		return nil, status.Error(codes.FailedPrecondition, "artifact belongs to a DEPLOY_UNIT_CHART app; set allow_override")
	}
	target := in.GetEnvironmentKey() + "/" + art.GetRepository()
	state := pb.PromotionState_PROMOTION_STATE_ACTIVE
	if in.GetEnvironmentKey() == "prod" {
		state = pb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL
	}
	cand := &pb.Promotion{EnvironmentKey: in.GetEnvironmentKey(), ArtifactId: art.GetArtifactId(), Repository: art.GetRepository(),
		Version: art.GetVersion(), Digest: art.GetDigest(), State: state, IsOverride: in.GetAllowOverride()}
	if in.GetDryRun() {
		return &pb.PromoteResponse{DryRun: true, Promotion: cand, Superseded: f.current[target]}, nil
	}
	if in.GetIdempotencyKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "idempotency_key is required")
	}
	if prior, ok := f.byKey[in.GetIdempotencyKey()]; ok {
		return prior, nil
	}
	f.writes++
	cand.PromotionId = fmt.Sprintf("p-%d", f.writes)
	resp := &pb.PromoteResponse{Promotion: cand, Superseded: f.current[target]}
	f.current[target] = cand
	f.byKey[in.GetIdempotencyKey()] = resp
	return resp, nil
}

func (f *fakePromotionRegistry) setPromoter(token, env string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.promoters[token][env] = ok
}

func (f *fakePromotionRegistry) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

func (f *fakePromotionRegistry) lastRequest() *pb.PromoteRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return nil
	}
	return f.requests[len(f.requests)-1]
}

type promoteHarness struct {
	backend *fakePromotionRegistry
	url     string
}

// newPromoteHarness serves the real MCP server over HTTP with the real
// user-token dial option to an in-process fake registry.
func newPromoteHarness(t *testing.T) *promoteHarness {
	t.Helper()
	backend := newFakePromotionRegistry()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterPromotionRegistryServer(gs, backend)
	pb.RegisterArtifactRegistryServer(gs, backend)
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

	reg := &RegistryClient{Promotion: pb.NewPromotionRegistryClient(conn), Artifact: pb.NewArtifactRegistryClient(conn)}
	confirmer, err := confirm.New(bytes.Repeat([]byte("k"), confirm.MinKeyLen), confirm.MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(reg, testUIBase, confirmer, sdktrace.NewTracerProvider().Tracer("test"), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(NewHandler(mh, fakeVerifier{
		"tok-alice":  {Subject: "alice"},
		"tok-viewer": {Subject: "viewer"},
	}, "https://issuer.example", ""))
	t.Cleanup(ts.Close)
	return &promoteHarness{backend: backend, url: ts.URL}
}

func (h *promoteHarness) session(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	s, err := connectHTTP(h.url, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func callPromote(t *testing.T, s *mcp.ClientSession, args map[string]any) (promoteOut, *mcp.CallToolResult) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: PromoteToolName, Arguments: args})
	if err != nil {
		t.Fatalf("promote(%v): %v", args, err)
	}
	var out promoteOut
	if !res.IsError {
		raw, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode promote output %s: %v", raw, err)
		}
	}
	return out, res
}

// previewThenConfirm previews args, then repeats them with the issued token.
func previewThenConfirm(t *testing.T, s *mcp.ClientSession, args map[string]any) (promoteOut, *mcp.CallToolResult) {
	t.Helper()
	pre, res := callPromote(t, s, args)
	if res.IsError || pre.Pending == nil {
		t.Fatalf("preview %v failed: %q", args, resultText(res))
	}
	confirmed := map[string]any{"confirmation_token": pre.Pending.ConfirmationToken}
	for k, v := range args {
		confirmed[k] = v
	}
	return callPromote(t, s, confirmed)
}

func TestPromotePreviewShowsTransitionAndWritesNothing(t *testing.T) {
	h := newPromoteHarness(t)
	s := h.session(t, "tok-alice")
	out, res := callPromote(t, s, map[string]any{
		"artifact_id": "art-api", "environment": "staging", "reason": "ship", "idempotency_key": "k1",
	})
	if res.IsError || out.Pending == nil || out.Result != nil {
		t.Fatalf("preview: %q %+v", resultText(res), out)
	}
	p := out.Pending.Preview
	if p.From == nil || p.From.ArtifactID != "art-old" || p.From.Version != "v1.1.0" ||
		p.To.ArtifactID != "art-api" || p.To.Version != "v1.2.0" || p.OverrideRequired {
		t.Errorf("preview = %+v (from %+v)", p, p.From)
	}
	if !h.backend.lastRequest().GetDryRun() {
		t.Error("preview did not use dry_run")
	}
	if n := h.backend.writeCount(); n != 0 {
		t.Fatalf("preview wrote %d promotions", n)
	}
}

func TestPromoteOverrideRequiredPreviewAndAcknowledgement(t *testing.T) {
	h := newPromoteHarness(t)
	s := h.session(t, "tok-alice")
	unacked := map[string]any{"artifact_id": "art-chart-img", "environment": "dev", "idempotency_key": "k-ov"}

	pre, res := callPromote(t, s, unacked)
	if res.IsError || pre.Pending == nil {
		t.Fatalf("override preview errored instead of explaining: %q", resultText(res))
	}
	p := pre.Pending.Preview
	if !p.OverrideRequired || !strings.Contains(p.OverrideReason, "chart-deployed app") ||
		!strings.Contains(p.OverrideReason, "art-chart-img") || p.To.ArtifactID != "art-chart-img" {
		t.Errorf("override preview = %+v", p)
	}

	// The previewed, unacknowledged call confirmed as-is is refused.
	_, res = previewThenConfirm(t, s, unacked)
	if !res.IsError || !strings.Contains(resultText(res), ErrOverrideNotAcknowledged.Error()) ||
		!strings.Contains(resultText(res), "acknowledge_override=true") {
		t.Errorf("unacknowledged confirm: IsError=%v text=%q", res.IsError, resultText(res))
	}
	if n := h.backend.writeCount(); n != 0 {
		t.Fatalf("unacknowledged confirm wrote %d promotions", n)
	}

	acked := map[string]any{"artifact_id": "art-chart-img", "environment": "dev", "idempotency_key": "k-ov", "acknowledge_override": true}
	out, res := previewThenConfirm(t, s, acked)
	if res.IsError || out.Result == nil {
		t.Fatalf("acknowledged confirm: %q", resultText(res))
	}
	if !h.backend.lastRequest().GetAllowOverride() || h.backend.writeCount() != 1 {
		t.Errorf("acknowledged confirm: allow_override=%v writes=%d", h.backend.lastRequest().GetAllowOverride(), h.backend.writeCount())
	}
}

// A token from one call does not confirm a different one.
func TestPromoteConfirmWithDifferentArgsRefused(t *testing.T) {
	h := newPromoteHarness(t)
	s := h.session(t, "tok-alice")
	pre, res := callPromote(t, s, map[string]any{"artifact_id": "art-api", "environment": "dev", "idempotency_key": "k"})
	if res.IsError {
		t.Fatal(resultText(res))
	}
	_, res = callPromote(t, s, map[string]any{"artifact_id": "art-api", "environment": "staging", "reason": "x",
		"idempotency_key": "k", "confirmation_token": pre.Pending.ConfirmationToken})
	if !res.IsError || !strings.Contains(resultText(res), confirm.ErrArgsDiffer.Error()) {
		t.Errorf("differing confirm: IsError=%v text=%q", res.IsError, resultText(res))
	}
	if n := h.backend.writeCount(); n != 0 {
		t.Fatalf("differing confirm wrote %d promotions", n)
	}
}

func TestPromoteReasonPassedThroughUnchanged(t *testing.T) {
	h := newPromoteHarness(t)
	s := h.session(t, "tok-alice")

	// Above dev: the caller's reason reaches the registry verbatim.
	out, res := previewThenConfirm(t, s, map[string]any{"artifact_id": "art-api", "environment": "staging",
		"reason": "  hotfix for #12  ", "idempotency_key": "k-r1"})
	if res.IsError || out.Result == nil {
		t.Fatalf("staging promote: %q", resultText(res))
	}
	if got := h.backend.lastRequest().GetReason(); got != "  hotfix for #12  " {
		t.Errorf("registry got reason %q", got)
	}

	// dev with no reason: not auto-filled, not refused by the tool.
	out, res = previewThenConfirm(t, s, map[string]any{"artifact_id": "art-api", "environment": "dev", "idempotency_key": "k-r2"})
	if res.IsError || out.Result == nil {
		t.Fatalf("dev promote without reason: %q", resultText(res))
	}
	if got := h.backend.lastRequest().GetReason(); got != "" {
		t.Errorf("tool auto-filled reason %q", got)
	}

	// Above dev with no reason: the registry's own refusal comes back.
	before := h.backend.writeCount()
	_, res = callPromote(t, s, map[string]any{"artifact_id": "art-api", "environment": "staging", "idempotency_key": "k-r3"})
	if !res.IsError || !strings.Contains(resultText(res), "reason is required") {
		t.Errorf("staging without reason: IsError=%v text=%q", res.IsError, resultText(res))
	}
	if h.backend.writeCount() != before {
		t.Error("refused promote wrote a promotion")
	}
}

func TestPromotePermissionDeniedPropagated(t *testing.T) {
	h := newPromoteHarness(t)

	// A caller with no promoter role is denied by the registry at preview.
	viewer := h.session(t, "tok-viewer")
	_, res := callPromote(t, viewer, map[string]any{"artifact_id": "art-api", "environment": "dev", "idempotency_key": "k-v"})
	if !res.IsError || !strings.Contains(resultText(res), "PermissionDenied") ||
		!strings.Contains(resultText(res), "promoter role required") {
		t.Errorf("viewer preview: IsError=%v text=%q", res.IsError, resultText(res))
	}

	// A role lost between preview and confirm is denied at confirm.
	alice := h.session(t, "tok-alice")
	args := map[string]any{"artifact_id": "art-api", "environment": "dev", "idempotency_key": "k-a"}
	pre, res := callPromote(t, alice, args)
	if res.IsError {
		t.Fatal(resultText(res))
	}
	h.backend.setPromoter("tok-alice", "dev", false)
	args["confirmation_token"] = pre.Pending.ConfirmationToken
	_, res = callPromote(t, alice, args)
	if !res.IsError || !strings.Contains(resultText(res), "PermissionDenied") {
		t.Errorf("confirm without role: IsError=%v text=%q", res.IsError, resultText(res))
	}
	if n := h.backend.writeCount(); n != 0 {
		t.Fatalf("denied promotes wrote %d promotions", n)
	}
}

func TestPromoteRetrySameKeyReturnsSamePromotion(t *testing.T) {
	h := newPromoteHarness(t)
	s := h.session(t, "tok-alice")
	args := map[string]any{"artifact_id": "art-api", "environment": "dev", "idempotency_key": "k-same"}
	first, res := previewThenConfirm(t, s, args)
	if res.IsError || first.Result == nil {
		t.Fatalf("first: %q", resultText(res))
	}
	r := first.Result
	if r.PromotionID == "" || r.URL != "https://registry.example/promotions/"+r.PromotionID || r.State != "active" || !r.Terminal {
		t.Errorf("first result = %+v", r)
	}
	if h.backend.lastRequest().GetIdempotencyKey() != "k-same" {
		t.Errorf("registry got idempotency key %q", h.backend.lastRequest().GetIdempotencyKey())
	}

	// Retry the confirmed call verbatim, then via a fresh preview/confirm.
	again, res := callPromote(t, s, map[string]any{"artifact_id": "art-api", "environment": "dev", "idempotency_key": "k-same",
		"confirmation_token": mustToken(t, s, args)})
	if res.IsError || again.Result == nil || again.Result.PromotionID != r.PromotionID {
		t.Errorf("retry: %q %+v", resultText(res), again.Result)
	}
	again2, res := previewThenConfirm(t, s, args)
	if res.IsError || again2.Result == nil || again2.Result.PromotionID != r.PromotionID {
		t.Errorf("re-preview retry: %q %+v", resultText(res), again2.Result)
	}
	if n := h.backend.writeCount(); n != 1 {
		t.Fatalf("retries wrote %d promotions, want 1", n)
	}
}

func mustToken(t *testing.T, s *mcp.ClientSession, args map[string]any) string {
	t.Helper()
	pre, res := callPromote(t, s, args)
	if res.IsError || pre.Pending == nil {
		t.Fatalf("preview: %q", resultText(res))
	}
	return pre.Pending.ConfirmationToken
}

func TestPromotePendingApprovalReportedNonTerminal(t *testing.T) {
	h := newPromoteHarness(t)
	s := h.session(t, "tok-alice")
	out, res := previewThenConfirm(t, s, map[string]any{"artifact_id": "art-api", "environment": "prod",
		"reason": "release", "idempotency_key": "k-prod"})
	if res.IsError || out.Result == nil {
		t.Fatalf("prod promote: %q", resultText(res))
	}
	if out.Result.State != "pending_approval" || out.Result.Terminal || out.Result.PromotionID == "" {
		t.Errorf("prod result = %+v, want pending_approval and non-terminal", out.Result)
	}
}

func TestIsTerminalPromotionState(t *testing.T) {
	for s, want := range map[pb.PromotionState]bool{
		pb.PromotionState_PROMOTION_STATE_UNSPECIFIED:      false,
		pb.PromotionState_PROMOTION_STATE_PENDING_APPROVAL: false,
		pb.PromotionState_PROMOTION_STATE_ACTIVE:           true,
		pb.PromotionState_PROMOTION_STATE_SUPERSEDED:       true,
		pb.PromotionState_PROMOTION_STATE_FAILED:           true,
	} {
		if got := isTerminalPromotionState(s); got != want {
			t.Errorf("isTerminalPromotionState(%s) = %v, want %v", s, got, want)
		}
	}
}
