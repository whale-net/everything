package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	gateTestAudience   = "https://queue-mcp.test.example/"
	gateTestIssuer     = "whagent-net"
	gateKeycloakIssuer = "https://keycloak.test/realms/fcm"
	gateTestKeyID      = "gate-key-1"
	gateTimeoutResult  = "timeout: the echo did not answer; nothing was saved"
)

// gateKeys holds whagent-net's test signing key and the verifier that trusts it.
type gateKeys struct {
	priv     ed25519.PrivateKey
	signer   *whagent.Signer
	verifier *whagent.Verifier
}

func newGateKeys(t *testing.T) gateKeys {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := whagent.New(priv, gateTestIssuer, gateTestKeyID)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := whagent.NewVerifierFromKey(pub, gateTestIssuer)
	if err != nil {
		t.Fatal(err)
	}
	return gateKeys{priv: priv, signer: signer, verifier: verifier}
}

// mintGateToken mints a whagent-net token for alice acting through agent-7 in session sess-9.
func mintGateToken(t *testing.T, signer *whagent.Signer, audience string) string {
	t.Helper()
	tok, err := signer.Mint(context.Background(), whagent.MintRequest{
		Subject:       "alice",
		SubjectIssuer: gateKeycloakIssuer,
		Actor:         whagent.Actor{Subject: "agent-sub", AgentID: "agent-7"},
		SessionID:     "sess-9",
		Audience:      audience,
	})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	return tok
}

// gatePersonLog records the person each echo call was handed.
type gatePersonLog struct {
	mu     sync.Mutex
	people []Person
}

func (l *gatePersonLog) add(p Person) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.people = append(l.people, p)
}

func (l *gatePersonLog) all() []Person {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Person(nil), l.people...)
}

// gateNoInputSchema declares an object with no properties and additionalProperties false.
func gateNoInputSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:                 "object",
		Properties:           map[string]*jsonschema.Schema{},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

// gateHTTPServer serves one echo_person tool behind the real auth gate, as main.go does.
func gateHTTPServer(t *testing.T, keys gateKeys, tracer trace.Tracer, seen *gatePersonLog) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	spec := ToolSpec{
		Name:        "echo_person",
		Description: "echoes the verified person is on the server",
		InputSchema: gateNoInputSchema(),
		Handler: func(_ context.Context, person Person, _ json.RawMessage) (string, error) {
			seen.add(person)
			return "hello", nil
		},
		TimeoutResult: gateTimeoutResult,
	}
	reg, err := NewRegistry([]ToolSpec{spec}, logger, tracer)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fcm-queue-mcp", Version: "test"}, nil)
	reg.Install(srv)

	auth := Auth{Verifier: keys.verifier, Audience: gateTestAudience, Logger: logger}
	mux := http.NewServeMux()
	mux.Handle("/", auth.Wrap(mcpobs.NewStreamableHandler(srv)))
	ts := httptest.NewServer(mcpobs.NewHTTPHandler(mux, "fcm-queue-mcp-test"))
	t.Cleanup(ts.Close)
	return ts
}

// gateBearerRT adds a bearer token, and optionally a traceparent, to every request.
type gateBearerRT struct {
	token       string
	traceparent string
}

func (rt gateBearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	c := r.Clone(r.Context())
	if rt.token != "" {
		c.Header.Set("Authorization", "Bearer "+rt.token)
	}
	if rt.traceparent != "" {
		c.Header.Set("Traceparent", rt.traceparent)
	}
	return http.DefaultTransport.RoundTrip(c)
}

func gateConnect(ctx context.Context, url, token, traceparent string) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "gate-client", Version: "test"}, nil)
	return client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: gateBearerRT{token: token, traceparent: traceparent}},
	}, nil)
}

// gateRawPost sends one raw JSON-RPC body and returns the status and body.
func gateRawPost(t *testing.T, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const (
	gateInitializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"gate","version":"test"}}}`
	gateListBody       = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	gateCallBody       = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo_person","arguments":{}}}`
)

// Missing or unverifiable tokens are refused on every method, with the one fixed body.
func TestGateRefusesMissingOrBadTokenOnConnectListAndCall(t *testing.T) {
	keys := newGateKeys(t)
	otherKeys := newGateKeys(t)
	otherIssuer, err := whagent.New(keys.priv, "someone-else", gateTestKeyID)
	if err != nil {
		t.Fatal(err)
	}
	ts := gateHTTPServer(t, keys, trace.NewNoopTracerProvider().Tracer("gate"), &gatePersonLog{})

	cases := map[string]string{
		"no token":               "",
		"not a token":            "not-a-jwt",
		"signed by another key":  mintGateToken(t, otherKeys.signer, gateTestAudience),
		"wrong audience":         mintGateToken(t, keys.signer, "https://elsewhere.test.example/"),
		"wrong issuer, same key": mintGateToken(t, otherIssuer, gateTestAudience),
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			for _, body := range []string{gateInitializeBody, gateListBody, gateCallBody} {
				status, got := gateRawPost(t, ts.URL, token, body)
				if status != http.StatusUnauthorized || got != "unauthenticated" {
					t.Errorf("%s: status %d body %q, want 401 %q", body[:40], status, got, "unauthenticated")
				}
			}
			if _, err := gateConnect(context.Background(), ts.URL, token, ""); err == nil {
				t.Error("SDK connect succeeded with a refused token")
			}
		})
	}
}

// A verified token reaches list and call, and the handler receives exactly the verified person.
func TestGateVerifiedTokenListsCallsAndPassesVerifiedPerson(t *testing.T) {
	keys := newGateKeys(t)
	seen := &gatePersonLog{}
	ts := gateHTTPServer(t, keys, trace.NewNoopTracerProvider().Tracer("gate"), seen)
	ctx := context.Background()

	session, err := gateConnect(ctx, ts.URL, mintGateToken(t, keys.signer, gateTestAudience), "")
	if err != nil {
		t.Fatalf("connect with a verified token: %v", err)
	}
	defer session.Close()

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "echo_person" {
		t.Fatalf("tools = %+v, want only echo_person", list.Tools)
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo_person", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError || textOf(t, res) != "hello" {
		t.Errorf("echo result %q (error=%v), want hello", textOf(t, res), res.IsError)
	}

	people := seen.all()
	want := Person{SubjectIssuer: gateKeycloakIssuer, Subject: "alice", AgentID: "agent-7", SessionID: "sess-9"}
	if len(people) != 1 || people[0] != want {
		t.Errorf("handler persons = %+v, want [%+v]", people, want)
	}
}

// An unknown tool name and a refused input both answer with an ordinary result.
func TestGateUnknownToolAndStrictInputAnswerOrdinarily(t *testing.T) {
	keys := newGateKeys(t)
	seen := &gatePersonLog{}
	ts := gateHTTPServer(t, keys, trace.NewNoopTracerProvider().Tracer("gate"), seen)
	ctx := context.Background()
	session, err := gateConnect(ctx, ts.URL, mintGateToken(t, keys.signer, gateTestAudience), "")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	unknown, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "drop_everything", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("unknown tool returned a protocol error, want an ordinary result: %v", err)
	}
	if !unknown.IsError || textOf(t, unknown) != "no tool by that name on this server" {
		t.Errorf("unknown tool: %q (error=%v)", textOf(t, unknown), unknown.IsError)
	}

	refused, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo_person", Arguments: map[string]any{"extra": 1}})
	if err != nil {
		t.Fatalf("refused input returned a protocol error: %v", err)
	}
	if !refused.IsError || !strings.HasPrefix(textOf(t, refused), outcomeInvalidInput) {
		t.Errorf("refused input: %q (error=%v)", textOf(t, refused), refused.IsError)
	}
	if len(seen.all()) != 0 {
		t.Error("handler ran for an unknown tool or refused input")
	}
}

// Two instances of the stateless server answer one client's calls in turn.
func TestGateTwoInstancesAnswerCallsInTurn(t *testing.T) {
	keys := newGateKeys(t)
	seen := &gatePersonLog{}
	instances := []*httptest.Server{
		gateHTTPServer(t, keys, trace.NewNoopTracerProvider().Tracer("gate"), seen),
		gateHTTPServer(t, keys, trace.NewNoopTracerProvider().Tracer("gate"), seen),
	}
	token := mintGateToken(t, keys.signer, gateTestAudience)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		session, err := gateConnect(ctx, instances[i%2].URL, token, "")
		if err != nil {
			t.Fatalf("call %d: connect: %v", i, err)
		}
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo_person", Arguments: map[string]any{}})
		session.Close()
		if err != nil || res.IsError || textOf(t, res) != "hello" {
			t.Fatalf("call %d on instance %d failed: err=%v", i, i%2, err)
		}
	}
	if got := len(seen.all()); got != 4 {
		t.Errorf("handled calls = %d, want 4", got)
	}
}

// The tool span nests under the caller's trace, and carries the outcome without user text.
func TestGateToolSpanChildOfIncomingTrace(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	keys := newGateKeys(t)
	ts := gateHTTPServer(t, keys, tp.Tracer("gate"), &gatePersonLog{})
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const parentSpanID = "00f067aa0ba902b7"
	ctx := context.Background()
	session, err := gateConnect(ctx, ts.URL, mintGateToken(t, keys.signer, gateTestAudience), "00-"+traceID+"-"+parentSpanID+"-01")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "echo_person", Arguments: map[string]any{}}); err != nil {
		t.Fatalf("CallTool: %v", err)
	}

	var tool tracetest.SpanStub
	for _, s := range exporter.GetSpans() {
		if s.Name == "mcp.tool/echo_person" {
			tool = s
		}
	}
	if tool.Name == "" {
		t.Fatal("no mcp.tool/echo_person span exported")
	}
	if got := tool.SpanContext.TraceID().String(); got != traceID {
		t.Errorf("tool span trace = %s, want the incoming %s", got, traceID)
	}
	got := map[string]string{}
	for _, kv := range tool.Attributes {
		got[string(kv.Key)] = kv.Value.Emit()
	}
	for k, v := range map[string]string{
		"mcp.tool":           "echo_person",
		"agent.id":           "agent-7",
		"whagent.session_id": "sess-9",
		"fcm.outcome":        outcomeOK,
	} {
		if got[k] != v {
			t.Errorf("span attribute %s = %q, want %q", k, got[k], v)
		}
	}
	for k, v := range got {
		if strings.Contains(v, "alice") || strings.Contains(v, gateKeycloakIssuer) {
			t.Errorf("span attribute %s carries the person's identity", k)
		}
	}
}

// textOf returns the single text content of a tool result.
func textOf(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("result has %d content items, want 1", len(res.Content))
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want *mcp.TextContent", res.Content[0])
	}
	return text.Text
}
