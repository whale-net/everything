package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/whagent"
)

const (
	whagentClaimTestIssuer     = "https://whagent-net.test"
	whagentClaimTestAudience   = "https://leaflab-mcp.test/claim"
	whagentClaimTestKeyID      = "whagent-claim-test-key"
	whagentClaimTestUserIssuer = "https://keycloak.test/realms/leaflab"
	whagentClaimTestSubject    = "claim-user-1"
)

type whagentClaimTestKey struct {
	signer *whagent.Signer
}

func newWhagentClaimTestKey(t *testing.T, issuer string) whagentClaimTestKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := whagent.New(priv, issuer, whagentClaimTestKeyID)
	require.NoError(t, err)
	return whagentClaimTestKey{signer: signer}
}

func (k whagentClaimTestKey) mint(t *testing.T, mutate func(*whagent.MintRequest)) string {
	t.Helper()
	req := whagent.MintRequest{
		Subject:       whagentClaimTestSubject,
		SubjectIssuer: whagentClaimTestUserIssuer,
		Actor:         whagent.Actor{Subject: "setup-agent-actor", AgentID: "leaflab-setup-help-v1"},
		SessionID:     "whagent-session-1",
		Audience:      whagentClaimTestAudience,
		TTL:           2 * time.Minute,
	}
	if mutate != nil {
		mutate(&req)
	}
	token, err := k.signer.Mint(context.Background(), req)
	require.NoError(t, err)
	return token
}

func serveWhagentClaimJWKS(t *testing.T, signer *whagent.Signer) *httptest.Server {
	t.Helper()
	jwks, err := signer.JWKS()
	require.NoError(t, err)
	body, err := json.Marshal(jwks)
	require.NoError(t, err)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func whagentClaimTestConfig(jwksURL string) Config {
	return Config{
		WhagentJWKSURL:  jwksURL,
		WhagentIssuer:   whagentClaimTestIssuer,
		WhagentAudience: whagentClaimTestAudience,
	}
}

func captureWhagentClaimForwardedToken(t *testing.T) {
	t.Helper()
	orig := withUserToken
	withUserToken = func(ctx context.Context, token string) context.Context {
		return context.WithValue(ctx, writeGateTokenKey{}, token)
	}
	t.Cleanup(func() { withUserToken = orig })
}

type whagentClaimForbiddenExchanger struct {
	called bool
}

func (e *whagentClaimForbiddenExchanger) Exchange(context.Context, string) (string, *grpcauth.Claims, error) {
	e.called = true
	return "", nil, errors.New("claim callers must not use grant exchange")
}

type whagentClaimForbiddenVerifier struct {
	called bool
}

func (v *whagentClaimForbiddenVerifier) Verify(context.Context, string) (CallerIdentity, error) {
	v.called = true
	return CallerIdentity{}, errors.New("sign_in verifier must not run for a claim")
}

type whagentClaimObservability struct {
	logs     *bytes.Buffer
	exporter *tracetest.InMemoryExporter
}

func newWhagentClaimObservability(t *testing.T) *whagentClaimObservability {
	t.Helper()
	logs := &bytes.Buffer{}
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prevTP, prevProp, prevLog := otel.GetTracerProvider(), otel.GetTextMapPropagator(), slog.Default()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(prevLog)
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_ = tp.Shutdown(context.Background())
	})
	return &whagentClaimObservability{logs: logs, exporter: exporter}
}

func newWhagentClaimTestHandler(t *testing.T, cfg Config, client LeafLabMCPClient, verifier TokenVerifier, exchanger TokenExchanger) http.Handler {
	t.Helper()
	handler, err := NewMCPHandlerWithOptions(cfg, client, verifier, exchanger)
	require.NoError(t, err)
	return handler
}

type whagentClaimRecordingConn struct {
	grpc.ClientConnInterface

	mu        sync.Mutex
	calls     []toolRPCCall
	responses map[string]proto.Message
}

func (c *whagentClaimRecordingConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, _ := ctx.Value(writeGateTokenKey{}).(string)
	c.calls = append(c.calls, toolRPCCall{method: method, req: proto.Clone(args.(proto.Message)), token: token})
	if resp := c.responses[method]; resp != nil {
		proto.Merge(reply.(proto.Message), resp)
	}
	return nil
}

func whagentClaimReadResponses() map[string]proto.Message {
	responses := map[string]proto.Message{
		apiMethodPrefix + "GetRegionTree":   &leaflabapipb.GetRegionTreeResponse{},
		apiMethodPrefix + "ListSensors":     &leaflabapipb.ListSensorsResponse{},
		apiMethodPrefix + "GetUserSettings": &leaflabapipb.GetUserSettingsResponse{TimeZone: "UTC"},
		apiMethodPrefix + "QueryReadings":   &leaflabapipb.QueryReadingsResponse{},
	}
	for _, tc := range toolRPCReadCases() {
		responses[apiMethodPrefix+tc.rpc] = tc.resp
	}
	return responses
}

func whagentClaimRegisteredTools(t *testing.T) []*mcp.Tool {
	t.Helper()
	handler := newWhagentClaimTestHandler(t, Config{}, &fakeLeafLabClient{},
		&fakeTokenVerifier{caller: CallerIdentity{Identity: "signin-user", Origin: apitoken.OriginSignIn}}, nil)
	session := connectWriteGate(t, handler, "ll_signin")
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	require.Empty(t, listed.NextCursor, "the test must enumerate every registered tool")
	return listed.Tools
}

func whagentClaimToolText(res *mcp.CallToolResult) string {
	var text strings.Builder
	if res == nil {
		return ""
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String()
}

func TestWhagentClaimAuth_VerifiedClaimForwardedAsCredential(t *testing.T) {
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)

	conn := &toolRPCConn{resp: &leaflabapipb.ListBoardsWithStateResponse{}}
	exchanger := &whagentClaimForbiddenExchanger{}
	verifier := &whagentClaimForbiddenVerifier{}
	handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
		leaflabapipb.NewLeafLabAPIClient(conn), verifier, exchanger)
	session := connectWriteGate(t, handler, token)

	res, text := toolRPCCallTool(t, session, "list_boards", `{}`)

	require.False(t, res.IsError, text)
	require.Len(t, conn.calls, 1)
	assert.Equal(t, apiMethodPrefix+"ListBoardsWithState", conn.calls[0].method)
	assert.Equal(t, token, conn.calls[0].token, "the verified claim itself must be forwarded to leaflab-api")
	assert.False(t, exchanger.called, "a verified claim needs no grant exchange or separate consent")
	assert.False(t, verifier.called, "the sign_in verifier must not be consulted for a whagent claim")
}

func TestWhagentClaimAuth_EveryAllowedReadToolForwardsClaim(t *testing.T) {
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)

	calls := []struct{ tool, args string }{
		{tool: "find_locations", args: `{}`},
		{tool: "find_sensors", args: `{}`},
		{tool: "reading_summary", args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`},
		{tool: "reading_series", args: `{"from":"2026-05-01T00:00:00Z","to":"2026-05-02T00:00:00Z","time_zone":"UTC"}`},
		{tool: "plan_mux_wiring", args: `{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`},
	}
	for _, tc := range toolRPCReadCases() {
		if claimToolAllowed(tc.tool) {
			calls = append(calls, struct{ tool, args string }{tool: tc.tool, args: tc.args})
		}
	}

	for _, call := range calls {
		t.Run(call.tool, func(t *testing.T) {
			conn := &whagentClaimRecordingConn{responses: whagentClaimReadResponses()}
			exchanger := &whagentClaimForbiddenExchanger{}
			verifier := &whagentClaimForbiddenVerifier{}
			handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
				leaflabapipb.NewLeafLabAPIClient(conn), verifier, exchanger)
			session := connectWriteGate(t, handler, token)

			res, text := toolRPCCallTool(t, session, call.tool, call.args)

			require.False(t, res.IsError, text)
			require.NotEmpty(t, conn.calls, "the tool must reach leaflab-api")
			for _, c := range conn.calls {
				assert.Equal(t, token, c.token, "method %s", c.method)
			}
			assert.False(t, exchanger.called)
			assert.False(t, verifier.called)
		})
	}
}

func TestWhagentClaimAuth_ClaimCallerIdentityIsClaimSubject(t *testing.T) {
	captureWhagentClaimForwardedToken(t)
	obs := newWhagentClaimObservability(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)
	handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
		leaflabapipb.NewLeafLabAPIClient(&whagentClaimRecordingConn{responses: whagentClaimReadResponses()}),
		&fakeTokenVerifier{}, nil)
	session := connectWriteGate(t, handler, token)

	res, text := toolRPCCallTool(t, session, "find_locations", `{}`)
	require.False(t, res.IsError, text)

	assert.Contains(t, obs.logs.String(), "mcp tool call handled")
	assert.Contains(t, obs.logs.String(), `"caller":"`+whagentClaimTestSubject+`"`)
	assert.NotContains(t, obs.logs.String(), token)
}

func TestWhagentClaimAuth_ToolsListAndRefusalEnumerateEveryRegisteredTool(t *testing.T) {
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)

	registeredTools := whagentClaimRegisteredTools(t)
	registered := map[string]*mcp.Tool{}
	for _, tool := range registeredTools {
		registered[tool.Name] = tool
	}
	require.NotEmpty(t, registered)

	handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL), &fakeLeafLabClient{},
		&fakeTokenVerifier{}, nil)
	session := connectWriteGate(t, handler, token)
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	require.Empty(t, listed.NextCursor)

	offered := map[string]bool{}
	for _, tool := range listed.Tools {
		offered[tool.Name] = true
	}

	expected := map[string]bool{}
	for name, tool := range registered {
		if claimToolAllowed(name) {
			expected[name] = true
		}
		_, isWrite := tool.Meta[writeRPCsMetaKey]
		if isWrite {
			assert.False(t, claimToolAllowed(name), "write tool %s must never be allowed for a claim caller", name)
			assert.False(t, offered[name], "write tool %s must never be offered to a claim caller", name)
		}
	}
	assert.Equal(t, slices.Sorted(maps.Keys(expected)), slices.Sorted(maps.Keys(offered)))

	for name := range claimToolAllowlist {
		tool, ok := registered[name]
		require.True(t, ok, "allowlisted tool %s is not registered", name)
		assert.True(t, offered[name], "allowlisted tool %s must be offered to a claim caller", name)
		_, isWrite := tool.Meta[writeRPCsMetaKey]
		assert.False(t, isWrite, "allowlisted tool %s must be a read tool", name)
	}
	for _, name := range []string{"create_enrolment_code", "create_repair_code", "get_enrolment_code_status"} {
		assert.False(t, claimToolAllowed(name), "secret tool %s must not be allowlisted", name)
		assert.False(t, offered[name], "secret tool %s must not be offered to a claim caller", name)
	}
	for name := range offered {
		tool := registered[name]
		if !assert.NotNil(t, tool, "offered tool %s is not a registered tool", name) {
			continue
		}
		if tool.Annotations != nil {
			assert.True(t, tool.Annotations.ReadOnlyHint, "offered tool %s must be read-only", name)
		}
	}

	conn := &whagentClaimRecordingConn{}
	refusalHandler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
		leaflabapipb.NewLeafLabAPIClient(conn), &fakeTokenVerifier{}, nil)
	refusalSession := connectWriteGate(t, refusalHandler, token)
	for _, tool := range registeredTools {
		if claimToolAllowed(tool.Name) {
			continue
		}
		t.Run("refuses "+tool.Name, func(t *testing.T) {
			res, err := refusalSession.CallTool(context.Background(), &mcp.CallToolParams{
				Name: tool.Name, Arguments: map[string]any{},
			})
			if err != nil {
				assert.Contains(t, err.Error(), "use LeafLab's pages instead")
			} else {
				require.NotNil(t, res)
				assert.True(t, res.IsError, "tool %s must be refused to a claim caller", tool.Name)
				assert.Contains(t, whagentClaimToolText(res), "use LeafLab's pages instead")
			}
			if claimSecretTools[tool.Name] {
				if err != nil {
					assert.Contains(t, err.Error(), "enrolment or re-pair codes")
				} else {
					assert.Contains(t, whagentClaimToolText(res), "enrolment or re-pair codes")
				}
			}
			assert.Empty(t, conn.calls, "a refused tool call must not reach leaflab-api")
		})
	}
}

func TestWhagentClaimAuth_RefusedToolCallEmitsSignalWithoutArguments(t *testing.T) {
	captureWhagentClaimForwardedToken(t)
	obs := newWhagentClaimObservability(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)
	handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
		leaflabapipb.NewLeafLabAPIClient(&whagentClaimRecordingConn{}), &fakeTokenVerifier{}, nil)
	session := connectWriteGate(t, handler, token)

	const marker = "whagent-claim-secret-argument-value"
	obs.logs.Reset()
	obs.exporter.Reset()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "rename_board",
		Arguments: map[string]any{"board_id": 3, "name": marker},
	})
	if err != nil {
		assert.Contains(t, err.Error(), "use LeafLab's pages instead")
	} else {
		require.NotNil(t, res)
		assert.True(t, res.IsError)
		assert.Contains(t, whagentClaimToolText(res), "use LeafLab's pages instead")
	}

	logText := obs.logs.String()
	assert.Contains(t, logText, "claim_tool_not_allowed")
	assert.Contains(t, logText, "rename_board")
	assert.NotContains(t, logText, marker)
	assert.NotContains(t, logText, token)

	var found bool
	for _, sp := range obs.exporter.GetSpans() {
		assert.NotContains(t, fmt.Sprintf("%+v", sp), marker)
		assert.NotContains(t, fmt.Sprintf("%+v", sp), token)
		if sp.Name != "whagent.claim.refused" {
			continue
		}
		found = true
		var cause string
		for _, a := range sp.Attributes {
			if a.Key == "whagent.claim.refusal_cause" {
				cause = a.Value.AsString()
			}
		}
		assert.Equal(t, "claim_tool_not_allowed", cause)
		var toolAttr string
		for _, a := range sp.Attributes {
			if a.Key == "mcp.tool" {
				toolAttr = a.Value.AsString()
			}
		}
		assert.Equal(t, "rename_board", toolAttr)
	}
	assert.True(t, found, "refused claim tool call must emit a whagent.claim.refused span")

	t.Run("secret tool cause", func(t *testing.T) {
		obs.logs.Reset()
		obs.exporter.Reset()
		_, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name: "create_repair_code", Arguments: map[string]any{"board_id": 3},
		})
		if err != nil {
			assert.Contains(t, err.Error(), "use LeafLab's pages instead")
		}
		assert.Contains(t, obs.logs.String(), "claim_secret_tool_refused")
		assert.NotContains(t, obs.logs.String(), token)
	})
}

func TestWhagentClaimAuth_AuthFailuresRefusedWithSignal(t *testing.T) {
	obs := newWhagentClaimObservability(t)
	validKey := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	validJWKS := serveWhagentClaimJWKS(t, validKey.signer)

	closedJWKS := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedJWKSURL := closedJWKS.URL
	closedJWKS.Close()

	signinVerifier := func() TokenVerifier {
		return &fakeTokenVerifier{caller: CallerIdentity{Identity: "signin-user", Origin: apitoken.OriginSignIn}}
	}

	cases := []struct {
		name        string
		wantCause   string
		wantMessage string
		setup       func(t *testing.T) (http.Handler, string)
	}{
		{
			name:        "whagent not configured",
			wantCause:   "whagent_auth_not_configured",
			wantMessage: "this whagent claim is not accepted here",
			setup: func(t *testing.T) (http.Handler, string) {
				return newWhagentClaimTestHandler(t, Config{}, &fakeLeafLabClient{}, signinVerifier(), nil),
					validKey.mint(t, nil)
			},
		},
		{
			name:        "partial config",
			wantCause:   "whagent_auth_not_configured",
			wantMessage: "this whagent claim is not accepted here",
			setup: func(t *testing.T) (http.Handler, string) {
				cfg := Config{WhagentJWKSURL: validJWKS.URL}
				return newWhagentClaimTestHandler(t, cfg, &fakeLeafLabClient{}, signinVerifier(), nil),
					validKey.mint(t, nil)
			},
		},
		{
			name:        "jwks unreachable",
			wantCause:   "claim_invalid_signature_or_jwks_unreachable",
			wantMessage: "invalid whagent claim",
			setup: func(t *testing.T) (http.Handler, string) {
				return newWhagentClaimTestHandler(t, whagentClaimTestConfig(closedJWKSURL), &fakeLeafLabClient{}, signinVerifier(), nil),
					validKey.mint(t, nil)
			},
		},
		{
			name:        "wrong signature",
			wantCause:   "claim_invalid_signature_or_jwks_unreachable",
			wantMessage: "invalid whagent claim",
			setup: func(t *testing.T) (http.Handler, string) {
				otherKey := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
				return newWhagentClaimTestHandler(t, whagentClaimTestConfig(validJWKS.URL), &fakeLeafLabClient{}, signinVerifier(), nil),
					otherKey.mint(t, nil)
			},
		},
		{
			name:        "wrong audience",
			wantCause:   "claim_wrong_audience",
			wantMessage: "invalid whagent claim",
			setup: func(t *testing.T) (http.Handler, string) {
				return newWhagentClaimTestHandler(t, whagentClaimTestConfig(validJWKS.URL), &fakeLeafLabClient{}, signinVerifier(), nil),
					validKey.mint(t, func(req *whagent.MintRequest) {
						req.Audience = "https://other-audience.test/claim"
					})
			},
		},
		{
			name:        "expired",
			wantCause:   "claim_expired",
			wantMessage: "invalid whagent claim",
			setup: func(t *testing.T) (http.Handler, string) {
				return newWhagentClaimTestHandler(t, whagentClaimTestConfig(validJWKS.URL), &fakeLeafLabClient{}, signinVerifier(), nil),
					validKey.mint(t, func(req *whagent.MintRequest) {
						req.TTL = time.Nanosecond
					})
			},
		},
		{
			name:        "issuer mismatch",
			wantCause:   "claim_unknown_issuer",
			wantMessage: "invalid whagent claim",
			setup: func(t *testing.T) (http.Handler, string) {
				otherIssuerKey := newWhagentClaimTestKey(t, "https://other-whagent.test")
				otherJWKS := serveWhagentClaimJWKS(t, otherIssuerKey.signer)
				return newWhagentClaimTestHandler(t, whagentClaimTestConfig(otherJWKS.URL), &fakeLeafLabClient{}, signinVerifier(), nil),
					otherIssuerKey.mint(t, nil)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs.logs.Reset()
			obs.exporter.Reset()
			handler, token := tc.setup(t)
			obs.logs.Reset()

			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.wantMessage)
			logText := obs.logs.String()
			assert.Contains(t, logText, "whagent claim refused")
			assert.Contains(t, logText, tc.wantCause)
			assert.NotContains(t, logText, token)

			var found bool
			for _, sp := range obs.exporter.GetSpans() {
				assert.NotContains(t, fmt.Sprintf("%+v", sp), token)
				if sp.Name != "whagent.claim.refused" {
					continue
				}
				found = true
				var cause string
				for _, a := range sp.Attributes {
					if a.Key == "whagent.claim.refusal_cause" {
						cause = a.Value.AsString()
					}
				}
				assert.Equal(t, tc.wantCause, cause)
			}
			assert.True(t, found, "an auth failure must emit a whagent.claim.refused span")
		})
	}
}

func TestWhagentClaimAuth_APIErrorsReachCaller(t *testing.T) {
	captureWhagentClaimForwardedToken(t)
	key := newWhagentClaimTestKey(t, whagentClaimTestIssuer)
	jwks := serveWhagentClaimJWKS(t, key.signer)
	token := key.mint(t, nil)

	cases := []struct {
		name     string
		tool     string
		args     string
		apiErr   error
		wantText string
	}{
		{
			name: "claim identity with no leaf lab user is an explicit error",
			tool: "find_locations", args: `{}`,
			apiErr:   status.Error(codes.PermissionDenied, "no leaflab_user found for identity claim-user-1"),
			wantText: "find_locations: PermissionDenied: no leaflab_user found",
		},
		{
			name: "board a claim user cannot see is not found",
			tool: "get_board", args: `{"board_id":42}`,
			apiErr:   status.Error(codes.NotFound, "board 42 not found"),
			wantText: "get_board: NotFound: board 42 not found",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := &toolRPCConn{err: tc.apiErr}
			handler := newWhagentClaimTestHandler(t, whagentClaimTestConfig(jwks.URL),
				leaflabapipb.NewLeafLabAPIClient(conn), &fakeTokenVerifier{}, nil)
			session := connectWriteGate(t, handler, token)

			res, text := toolRPCCallTool(t, session, tc.tool, tc.args)

			assert.True(t, res.IsError, "an API refusal must be reported as an explicit tool error")
			assert.Contains(t, text, tc.wantText)
			assert.Nil(t, res.StructuredContent, "an error must not look like an empty successful answer")
			require.Len(t, conn.calls, 1)
			assert.Equal(t, token, conn.calls[0].token)
		})
	}
}
