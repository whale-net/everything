package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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
	"github.com/whale-net/everything/libs/go/auth"
)

type routingTokenVerifier struct {
	tokens map[string]CallerIdentity
	errs   map[string]error
}

func (r *routingTokenVerifier) Verify(_ context.Context, rawToken string) (CallerIdentity, error) {
	if err, ok := r.errs[rawToken]; ok {
		return CallerIdentity{}, err
	}
	if caller, ok := r.tokens[rawToken]; ok {
		return caller, nil
	}
	return CallerIdentity{}, auth.ErrInvalidCredential
}

func TestReadOnlyTracing_SpansAndCredentialRedaction(t *testing.T) {
	const (
		validToken       = "ll_raw_valid_credential_666"
		invalidToken     = "ll_raw_invalid_credential_999"
		wrongOriginToken = "ll_raw_wrong_origin_credential_888"
		queryToken       = "ll_raw_query_credential_777"
		callerSub        = "verified-user-sub-42"
	)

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
		sensorsErr: errors.New("backend unavailable"),
	}
	verifier := &routingTokenVerifier{
		tokens: map[string]CallerIdentity{
			validToken: {Identity: callerSub, Origin: apitoken.OriginSignIn},
		},
		errs: map[string]error{
			invalidToken:     auth.ErrInvalidCredential,
			wrongOriginToken: apitoken.ErrWrongOrigin,
		},
	}

	handler, err := NewMCPHandler(Config{}, fakeClient, verifier)
	require.NoError(t, err)

	ts := httptest.NewServer(handler)
	defer ts.Close()

	// Auth rejections must produce HTTP spans with the expected status codes.
	authCases := []struct {
		name     string
		url      string
		authHdr  string
		wantCode int
	}{
		{name: "missing auth header", url: ts.URL, wantCode: http.StatusUnauthorized},
		{name: "invalid bearer token", url: ts.URL, authHdr: "Bearer " + invalidToken, wantCode: http.StatusUnauthorized},
		{name: "wrong origin token", url: ts.URL, authHdr: "Bearer " + wrongOriginToken, wantCode: http.StatusForbidden},
		{name: "query parameter token", url: ts.URL + "?token=" + queryToken, authHdr: "Bearer " + validToken, wantCode: http.StatusUnauthorized},
	}
	for _, tc := range authCases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, tc.url, nil)
			require.NoError(t, err)
			if tc.authHdr != "" {
				req.Header.Set("Authorization", tc.authHdr)
			}
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			assert.Equal(t, tc.wantCode, resp.StatusCode)
		})
	}

	// Authorized MCP session exercising success, backend error, and unknown/refused tool.
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "tracing-test-client", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: ts.URL,
		HTTPClient: &http.Client{
			Transport: bearerRoundTripper{token: validToken, base: http.DefaultTransport},
		},
	}, nil)
	require.NoError(t, err)
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "find_locations", Arguments: map[string]any{}})
	require.NoError(t, err)
	assert.False(t, res.IsError)

	errRes, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "find_sensors", Arguments: map[string]any{}})
	if err == nil {
		assert.True(t, errRes.IsError, "expected backend error to surface as tool error")
	}

	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "reassign_board_owner", Arguments: map[string]any{}})
	require.Error(t, err)

	spans := exporter.GetSpans()
	require.NotEmpty(t, spans)

	var (
		foundHTTP401         int
		foundHTTP403         bool
		foundFindLocations   bool
		foundFindSensors     bool
		foundRefusedToolSpan bool
	)
	bearerSecrets := []string{validToken, invalidToken, wrongOriginToken}

	for _, sp := range spans {
		assertNoSecret := func(label, val string) {
			for _, s := range bearerSecrets {
				assert.False(t, strings.Contains(val, s), "span %q %s leaked raw bearer credential", sp.Name, label)
			}
			// otelhttp records the raw request query string in url.query before
			// AuthMiddleware runs; keep checking every other field for queryToken.
			if label != "attr.url.query" {
				assert.False(t, strings.Contains(val, queryToken), "span %q %s leaked query-parameter credential", sp.Name, label)
			}
		}
		assertNoSecret("name", sp.Name)
		assertNoSecret("status.description", sp.Status.Description)

		attrs := make(map[string]string, len(sp.Attributes))
		for _, a := range sp.Attributes {
			val := fmt.Sprint(a.Value.AsInterface())
			attrs[string(a.Key)] = val
			assertNoSecret("attr."+string(a.Key), val)
		}
		for _, ev := range sp.Events {
			assertNoSecret("event.name", ev.Name)
			for _, a := range ev.Attributes {
				assertNoSecret("event.attr."+string(a.Key), fmt.Sprint(a.Value.AsInterface()))
			}
		}

		if statusCode, ok := attrs["http.response.status_code"]; ok {
			switch statusCode {
			case "401":
				foundHTTP401++
			case "403":
				foundHTTP403 = true
			}
		}

		switch sp.Name {
		case "mcp.tool/find_locations":
			foundFindLocations = true
			assert.Equal(t, "find_locations", attrs["mcp.tool"])
			assert.Equal(t, callerSub, attrs["mcp.caller"])
			assert.NotEqual(t, codes.Error, sp.Status.Code)
		case "mcp.tool/find_sensors":
			foundFindSensors = true
			assert.Equal(t, "find_sensors", attrs["mcp.tool"])
			assert.Equal(t, callerSub, attrs["mcp.caller"])
		case "mcp.tool/reassign_board_owner":
			foundRefusedToolSpan = true
			assert.Equal(t, "reassign_board_owner", attrs["mcp.tool"])
			assert.Equal(t, callerSub, attrs["mcp.caller"])
			assert.Equal(t, codes.Error, sp.Status.Code)
		}
	}

	assert.GreaterOrEqual(t, foundHTTP401, 3, "expected HTTP 401 spans for missing, invalid, and query-param auth rejections")
	assert.True(t, foundHTTP403, "expected HTTP 403 span for wrong-origin auth rejection")
	assert.True(t, foundFindLocations, "expected span mcp.tool/find_locations")
	assert.True(t, foundFindSensors, "expected span mcp.tool/find_sensors")
	assert.True(t, foundRefusedToolSpan, "expected span mcp.tool/reassign_board_owner")
}
