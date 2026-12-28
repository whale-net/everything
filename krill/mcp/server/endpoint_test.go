package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/auth/authtest"
)

const endpointTestBase = "https://krill.example.test"

// endpointHarness records which filters reached the tools, so a test can show
// that a refused request reached none.
type endpointHarness struct {
	handler http.Handler
	store   *authtest.BoundCredentialStore
	served  []mcpurl.Filter
}

func newEndpointHarness(t *testing.T) *endpointHarness {
	t.Helper()
	urls, err := mcpurl.New(endpointTestBase)
	require.NoError(t, err)
	h := &endpointHarness{store: authtest.NewBoundCredentialStore()}
	h.handler = NewHandler(EndpointConfig{
		Servers: func(f mcpurl.Filter) *mcp.Server {
			h.served = append(h.served, f)
			return New()
		},
		Credentials:         h.store,
		URLs:                urls,
		AuthorizationServer: "https://ui.example.test",
	})
	return h
}

func (h *endpointHarness) mint(t *testing.T, persona, resource string) string {
	t.Helper()
	token, _, err := h.store.MintBound(auth.WithPersona(t.Context(), persona), "user-1", resource)
	require.NoError(t, err)
	return token
}

func endpointListRequest(target, token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func (h *endpointHarness) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

func TestEndpoint_ServesTheTokensOwnURL(t *testing.T) {
	h := newEndpointHarness(t)
	token := h.mint(t, "reader", endpointTestBase+"/mcp?mode=readonly&personas=ops,spec")

	r := endpointListRequest("/mcp?personas=spec,ops&mode=readonly", token)
	r.Host = "elsewhere.example.test"
	w := h.do(r)
	assert.Equal(t, http.StatusOK, w.Code, "the Host header plays no part: %s", w.Body)
	assert.Empty(t, w.Header().Values("Mcp-Session-Id"))
	require.Len(t, h.served, 1)
	assert.Equal(t, "mode=readonly&personas=ops,spec", h.served[0].Query())
}

// A trailing "?" carries no parameters, so it names the unfiltered URL.
func TestEndpoint_BareQuestionMarkIsUnfiltered(t *testing.T) {
	h := newEndpointHarness(t)
	assert.Equal(t, http.StatusOK, h.do(endpointListRequest("/mcp?", h.mint(t, "reader", endpointTestBase+"/mcp"))).Code)
	assert.Equal(t, []mcpurl.Filter{{}}, h.served)
	assert.Equal(t, http.StatusUnauthorized, h.do(endpointListRequest("/mcp?", h.mint(t, "reader", endpointTestBase+"/mcp?mode=readonly"))).Code)
}

func TestEndpoint_RefusalsInOrder(t *testing.T) {
	h := newEndpointHarness(t)
	good := h.mint(t, "swarm_operator", endpointTestBase+"/mcp")
	for name, tc := range map[string]struct {
		target, token string
		session       bool
		want          int
	}{
		"filter before token":     {"/mcp?personas=nope", "", true, http.StatusBadRequest},
		"filter with good token":  {"/mcp?personas=nope", good, false, http.StatusBadRequest},
		"token before session id": {"/mcp", "", true, http.StatusUnauthorized},
		"session id":              {"/mcp", good, true, http.StatusNotFound},
		"wider token":             {"/mcp?personas=spec", good, false, http.StatusUnauthorized},
		"unknown persona":         {"/mcp", h.mint(t, "somebody", endpointTestBase+"/mcp"), false, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			r := endpointListRequest(tc.target, tc.token)
			if tc.session {
				r.Header["Mcp-Session-Id"] = []string{""} // present, even if empty
			}
			assert.Equal(t, tc.want, h.do(r).Code)
		})
	}
	assert.Empty(t, h.served, "no refused request may reach the tools")
}

func TestEndpoint_ServesNothingElse(t *testing.T) {
	h := newEndpointHarness(t)
	assert.Equal(t, http.StatusOK, h.do(httptest.NewRequest(http.MethodGet, "/healthz", nil)).Code)

	unfiltered := h.mint(t, "swarm_operator", endpointTestBase+"/mcp")
	for _, path := range []string{"/mcp/spec", "/mcp/design", "/mcp/work", "/mcp/ops", "/mcp/", "/", "/.well-known/oauth-protected-resource"} {
		// A credential bound to the very path asked for must not help either.
		for _, token := range []string{"", "unknown", unfiltered, h.mint(t, "swarm_operator", endpointTestBase+path)} {
			w := h.do(endpointListRequest(path, token))
			assert.Equal(t, http.StatusNotFound, w.Code, path)
			assert.Empty(t, w.Header().Get("WWW-Authenticate"), "%s must not ask for a sign-in", path)
		}
	}
	assert.Empty(t, h.served)
}

func TestEndpointMetadata_CORSAndMethods(t *testing.T) {
	h := newEndpointHarness(t)
	const path = "/.well-known/oauth-protected-resource/mcp"
	for _, tc := range []struct {
		method, query string
		want          int
	}{
		{http.MethodGet, "?personas=spec", http.StatusOK},
		{http.MethodOptions, "?personas=spec", http.StatusNoContent},
		{http.MethodPost, "?personas=spec", http.StatusMethodNotAllowed},
		{http.MethodGet, "?personas=nope", http.StatusBadRequest},
	} {
		w := h.do(httptest.NewRequest(tc.method, path+tc.query, nil))
		assert.Equal(t, tc.want, w.Code, "%s %s", tc.method, tc.query)
		assert.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestEndpoint_SpanCarriesTheCanonicalFilterAndNoToken(t *testing.T) {
	h := newEndpointHarness(t)
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = tp.Shutdown(t.Context()) })

	const token = "a-token-that-must-not-be-recorded"
	r := endpointListRequest("/mcp?personas=work,spec", token)
	ctx, span := tp.Tracer("test").Start(r.Context(), "request")
	h.do(r.WithContext(ctx))
	span.End()

	spans := exporter.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, []attribute.KeyValue{attribute.String("krill.mcp.filter", "personas=spec,work")}, spans[0].Attributes)
}
