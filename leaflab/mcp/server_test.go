package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
)

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(clone)
}

func TestNewMCPHandler_Validation(t *testing.T) {
	_, err := NewMCPHandler(Config{}, nil, &fakeTokenVerifier{})
	require.Error(t, err)

	_, err = NewMCPHandler(Config{}, &fakeLeafLabClient{}, nil)
	require.Error(t, err)
}

func TestNewMCPHandler_ToolsAndObservability(t *testing.T) {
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

	fakeClient := &fakeLeafLabClient{
		regionResp: &leaflabapipb.GetRegionTreeResponse{
			Regions: []*leaflabapipb.RegionTreeNode{
				{RegionId: 1, Name: "Home", FullPath: "Home", OwnerDisplayName: "Alice"},
			},
		},
	}
	verifier := &fakeTokenVerifier{
		caller: CallerIdentity{Identity: "verified-user-sub", Origin: apitoken.OriginSignIn},
	}

	handler, err := NewMCPHandler(Config{}, fakeClient, verifier)
	require.NoError(t, err)

	ts := httptest.NewServer(handler)
	defer ts.Close()

	// Unauthenticated request fails with 401 before reaching MCP.
	resp, err := http.Post(ts.URL, "application/json", nil)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Connect an MCP client using the stateless streamable HTTP transport.
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint: ts.URL,
		HTTPClient: &http.Client{
			Transport: bearerRoundTripper{
				token: "valid-signin-token",
				base:  http.DefaultTransport,
			},
		},
	}
	session, err := client.Connect(ctx, transport, nil)
	require.NoError(t, err)
	defer session.Close()

	// Every read tool declares itself read-only, and nothing else does.
	listed, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	require.NoError(t, err)
	var readOnlyNames []string
	for _, tool := range listed.Tools {
		require.NotNil(t, tool.Annotations, "tool %s must declare annotations", tool.Name)
		if tool.Annotations.ReadOnlyHint {
			readOnlyNames = append(readOnlyNames, tool.Name)
		}
	}
	assert.ElementsMatch(t, knownReadTools, readOnlyNames)

	// Tools that return board data or readings say what their results cover.
	described := map[string]string{}
	for _, tool := range listed.Tools {
		described[tool.Name] = tool.Description
	}
	for _, name := range ownershipScopedToolNames {
		require.Contains(t, described, name)
		assert.Contains(t, described[name], ownershipScopeNote, "tool %s", name)
	}

	// Call valid read tool.
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "find_locations",
		Arguments: map[string]any{},
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)

	// Call unknown tool; verified caller is refused and traced.
	_, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "delete_everything",
		Arguments: map[string]any{},
	})
	require.Error(t, err)

	var foundValidSpan, foundRefusedSpan bool
	for _, sp := range exporter.GetSpans() {
		attrs := make(map[string]string, len(sp.Attributes))
		for _, a := range sp.Attributes {
			attrs[string(a.Key)] = a.Value.AsString()
		}
		if sp.Name == "mcp.tool/find_locations" {
			foundValidSpan = true
			assert.Equal(t, "find_locations", attrs["mcp.tool"])
			assert.Equal(t, "verified-user-sub", attrs["mcp.caller"])
		}
		if sp.Name == "mcp.tool/delete_everything" {
			foundRefusedSpan = true
			assert.Equal(t, "delete_everything", attrs["mcp.tool"])
			assert.Equal(t, "verified-user-sub", attrs["mcp.caller"])
			assert.Equal(t, codes.Error, sp.Status.Code)
		}
	}
	assert.True(t, foundValidSpan, "expected span mcp.tool/find_locations")
	assert.True(t, foundRefusedSpan, "expected span mcp.tool/delete_everything")
}

func TestNewMCPHandler_ProtectedResourceMetadata(t *testing.T) {
	handler, err := NewMCPHandler(Config{
		PublicURL:     "https://leaflab-mcp.whalenet.dev/",
		AuthServerURL: "https://leaflab.whalenet.dev/",
	}, &fakeLeafLabClient{}, &fakeTokenVerifier{})
	require.NoError(t, err)

	ts := httptest.NewServer(handler)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/.well-known/oauth-protected-resource")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")

	var meta struct {
		Resource               string   `json:"resource"`
		AuthorizationServers   []string `json:"authorization_servers"`
		BearerMethodsSupported []string `json:"bearer_methods_supported"`
		ResourceName           string   `json:"resource_name"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&meta))
	assert.Equal(t, "https://leaflab-mcp.whalenet.dev", meta.Resource)
	assert.Equal(t, []string{"https://leaflab.whalenet.dev"}, meta.AuthorizationServers)
	assert.Equal(t, []string{"header"}, meta.BearerMethodsSupported)
	assert.Equal(t, "LeafLab MCP", meta.ResourceName)

	unauthResp, err := http.Post(ts.URL+"/", "application/json", nil)
	require.NoError(t, err)
	defer unauthResp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, unauthResp.StatusCode)
	assert.Equal(t, `Bearer resource_metadata="https://leaflab-mcp.whalenet.dev/.well-known/oauth-protected-resource"`, unauthResp.Header.Get("WWW-Authenticate"))
}

func TestNewMCPHandler_ProtectedResourceMetadataOmittedWhenUnconfigured(t *testing.T) {
	handler, err := NewMCPHandler(Config{}, &fakeLeafLabClient{}, &fakeTokenVerifier{})
	require.NoError(t, err)

	ts := httptest.NewServer(handler)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/.well-known/oauth-protected-resource")
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}
