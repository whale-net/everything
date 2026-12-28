package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/tools/app_registry/mcp/server/confirm"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// fakeEnvRegistry records the authorization metadata of every inbound call.
type fakeEnvRegistry struct {
	pb.UnimplementedEnvironmentRegistryServer
	mu    sync.Mutex
	auths []string
}

func (f *fakeEnvRegistry) ListEnvironments(ctx context.Context, _ *pb.ListEnvironmentsRequest) (*pb.ListEnvironmentsResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.mu.Lock()
	f.auths = append(f.auths, strings.Join(md.Get("authorization"), ","))
	f.mu.Unlock()
	return &pb.ListEnvironmentsResponse{Environments: []*pb.Environment{{}, {}}}, nil
}

func (f *fakeEnvRegistry) GetCallerAccess(ctx context.Context, _ *pb.GetCallerAccessRequest) (*pb.GetCallerAccessResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.mu.Lock()
	f.auths = append(f.auths, strings.Join(md.Get("authorization"), ","))
	f.mu.Unlock()
	return &pb.GetCallerAccessResponse{Roles: []string{}, Environments: []*pb.EnvironmentAccess{
		{EnvironmentKey: "dev", CanPromote: true}, {EnvironmentKey: "prod"}}}, nil
}

func (f *fakeEnvRegistry) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...)
}

type fakeVerifier map[string]*grpcauth.Claims

func (f fakeVerifier) Verify(_ context.Context, token string) (*grpcauth.Claims, error) {
	if c, ok := f[token]; ok {
		return c, nil
	}
	return nil, errors.New("unknown token")
}

type bearerRT struct{ token string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

type harness struct {
	backend *fakeEnvRegistry
	reg     *RegistryClient
	spans   *tracetest.SpanRecorder
	logs    *bytes.Buffer
	srv     *mcp.Server
}

// newHarness wires the real RegistryClient dial option (strict user-token
// credentials) to an in-process fake registry.
func newHarness(t *testing.T) *harness {
	t.Helper()
	backend := &fakeEnvRegistry{}
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterEnvironmentRegistryServer(gs, backend)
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

	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	logs := &bytes.Buffer{}
	reg := &RegistryClient{Environment: pb.NewEnvironmentRegistryClient(conn)}
	confirmer, err := confirm.New(bytes.Repeat([]byte("k"), confirm.MinKeyLen), confirm.MinValidity)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(reg, "", confirmer, tp.Tracer("test"), slog.New(slog.NewJSONHandler(logs, nil)))
	return &harness{backend: backend, reg: reg, spans: spans, logs: logs, srv: srv}
}

func (h *harness) httpServer(t *testing.T, v grpcauth.TokenVerifier) string {
	t.Helper()
	mh := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return h.srv }, nil)
	ts := httptest.NewServer(NewHandler(mh, v, "https://issuer.example", ""))
	t.Cleanup(ts.Close)
	return ts.URL
}

func connectHTTP(url, token string) (*mcp.ClientSession, error) {
	c := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "v0"}, nil)
	return c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: bearerRT{token}},
	}, nil)
}

func TestInboundTokenForwardedAsAuthorizationMetadata(t *testing.T) {
	h := newHarness(t)
	url := h.httpServer(t, fakeVerifier{
		"tok-alice": {Subject: "alice"},
		"tok-bob":   {Subject: "bob"},
	})
	ctx := context.Background()
	for _, tc := range []struct{ token, subject string }{{"tok-alice", "alice"}, {"tok-bob", "bob"}} {
		s, err := connectHTTP(url, tc.token)
		if err != nil {
			t.Fatalf("%s: connect: %v", tc.token, err)
		}
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: WhoamiToolName})
		s.Close()
		if err != nil || res.IsError {
			t.Fatalf("%s: whoami failed: err=%v res=%+v", tc.token, err, res)
		}
		out, _ := res.StructuredContent.(map[string]any)
		envs, _ := out["environments"].([]any)
		if out["subject"] != tc.subject || len(envs) != 2 {
			t.Errorf("%s: whoami = %v", tc.token, out)
		}
	}
	got := h.backend.calls()
	want := []string{"Bearer tok-alice", "Bearer tok-bob"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("registry saw authorization %q, want %q", got, want)
	}
}

func TestMissingOrInvalidTokenRejectedAtHTTP(t *testing.T) {
	h := newHarness(t)
	url := h.httpServer(t, fakeVerifier{"good": {Subject: "u"}})
	for _, tok := range []string{"", "bogus"} {
		if s, err := connectHTTP(url, tok); err == nil {
			s.Close()
			t.Fatalf("token %q: connect succeeded", tok)
		}
		resp, err := http.Post(url, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", tok, resp.StatusCode)
		}
	}
	if n := len(h.backend.calls()); n != 0 {
		t.Fatalf("registry called %d times for unauthenticated requests", n)
	}
}

// A tool call reaching the server without a caller token (here via an
// unauthenticated in-memory transport) is refused before any registry RPC.
func TestToolCallWithoutTokenRefusedBeforeRegistry(t *testing.T) {
	h := newHarness(t)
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

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: WhoamiToolName})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("whoami without token succeeded: %+v", res)
	}
	if err == nil {
		var msg string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				msg += tc.Text
			}
		}
		if !strings.Contains(msg, ErrNoBearerToken.Error()) {
			t.Errorf("error %q does not name the missing bearer token", msg)
		}
	}
	if n := len(h.backend.calls()); n != 0 {
		t.Fatalf("registry called %d times without a caller token", n)
	}
}

func TestCallerContext(t *testing.T) {
	if _, err := CallerContext(context.Background(), &mcp.CallToolRequest{}); !errors.Is(err, ErrNoBearerToken) {
		t.Fatalf("no token: err = %v, want ErrNoBearerToken", err)
	}
	if _, err := CallerContext(context.Background(), nil); !errors.Is(err, ErrNoBearerToken) {
		t.Fatalf("nil request: err = %v, want ErrNoBearerToken", err)
	}
}

// The registry client itself refuses an RPC whose context has no caller
// token: there is no service-account fallback.
func TestRegistryClientHasNoServiceAccountFallback(t *testing.T) {
	h := newHarness(t)
	if _, err := h.reg.Environment.ListEnvironments(context.Background(), &pb.ListEnvironmentsRequest{}); err == nil {
		t.Fatal("ListEnvironments without a user token succeeded")
	}
	if n := len(h.backend.calls()); n != 0 {
		t.Fatalf("registry called %d times without a caller token", n)
	}
}

func TestEachToolCallEmitsSpanAndLogLine(t *testing.T) {
	h := newHarness(t)
	url := h.httpServer(t, fakeVerifier{"tok": {Subject: "carol"}})
	s, err := connectHTTP(url, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 2; i++ {
		if _, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: WhoamiToolName}); err != nil {
			t.Fatal(err)
		}
	}
	var toolSpans int
	for _, sp := range h.spans.Ended() {
		if strings.Contains(sp.Name(), WhoamiToolName) {
			toolSpans++
		}
	}
	if toolSpans != 2 {
		t.Errorf("got %d whoami spans, want 2", toolSpans)
	}
	var lines int
	for _, l := range strings.Split(strings.TrimSpace(h.logs.String()), "\n") {
		if strings.Contains(l, WhoamiToolName) {
			lines++
			if !strings.Contains(l, "carol") {
				t.Errorf("log line lacks caller subject: %s", l)
			}
		}
	}
	if lines != 2 {
		t.Errorf("got %d whoami log lines, want 2:\n%s", lines, h.logs.String())
	}
}
