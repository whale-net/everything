package authdoor

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
)

const (
	doorMCPToken = "door-mcp-raw-token"
	doorDevToken = "door-dev-raw-token"
)

type doorResult struct {
	code   int
	caller Caller
	attrs  map[string]string
	logs   []map[string]any
	raw    string // everything logged or recorded on spans
}

// serveDoor runs one request through the same handler stack as the api
// binary; a Keycloak token carries the given realm roles.
func serveDoor(t *testing.T, roles []string, method, path, token string) doorResult {
	t.Helper()
	var out bytes.Buffer
	logging.Configure(logging.Config{ServiceName: "krill-api", JSONFormat: true, Writer: &out})
	out.Reset()
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))

	var res doorResult
	mux := http.NewServeMux()
	ok := func(_ http.ResponseWriter, r *http.Request) { res.caller, _ = FromContext(r.Context()) }
	mux.HandleFunc("GET /products/{id}", ok)
	mux.HandleFunc("POST /products", ok)
	mux.HandleFunc("/healthz", ok)

	cfg := Config{
		OIDC: fakeOIDC{claims: &grpcauth.Claims{
			Issuer: issuer, Subject: "door-sub", Roles: roles,
		}},
		OIDCIssuer: issuer,
		Roles:      server.RoleConfig{OperatorRole: "op", ReaderRole: "ro"},
		DevToken:   doorDevToken,
	}
	h := otelhttp.NewHandler(Middleware(cfg)(mux), "krill-api", otelhttp.WithTracerProvider(tp))
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res.code = rec.Code

	ended := spans.Ended()
	require.Len(t, ended, 1, "the door must annotate the existing server span, not add one")
	res.attrs = map[string]string{}
	res.raw = out.String()
	for _, kv := range ended[0].Attributes() {
		res.attrs[string(kv.Key)] = kv.Value.Emit()
		res.raw += "\n" + string(kv.Key) + "=" + kv.Value.Emit()
	}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m), line)
		res.logs = append(res.logs, m)
	}
	return res
}

func requireNoSecrets(t *testing.T, raw, token string) {
	t.Helper()
	for _, secret := range []string{token, "door-sub"} {
		if secret != "" {
			require.NotContains(t, raw, secret)
		}
	}
}

func TestDoorRecordedForEachAcceptedType(t *testing.T) {
	for _, tc := range []struct {
		token string
		door  Door
	}{
		{jwt(issuer), "oidc"},
		{doorDevToken, "dev_token"},
	} {
		t.Run(string(tc.door), func(t *testing.T) {
			res := serveDoor(t, []string{"op"}, "GET", "/products/secret-path-id", tc.token)
			require.Equal(t, 200, res.code)
			require.Equal(t, string(tc.door), res.attrs["krill.auth.door"])
			require.Equal(t, tc.door, res.caller.Door)
			requireNoSecrets(t, res.raw, tc.token)
			require.Empty(t, res.logs)
		})
	}
}

func TestRefusedCallsAndProbesRecordNoDoor(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, token string
		roles                     []string
		code                      int
	}{
		{"no token", "GET", "/products/x", "", nil, 401},
		{"mcp token", "GET", "/products/x", doorMCPToken, nil, 401},
		{"other issuer", "GET", "/products/x", jwt("https://whagent.example"), []string{"op"}, 401},
		{"no role", "GET", "/products/x", jwt(issuer), nil, 403},
		{"reader write", "POST", "/products", jwt(issuer), []string{"ro"}, 403},
		{"probe", "GET", "/healthz", jwt(issuer), []string{"op"}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := serveDoor(t, tc.roles, tc.method, tc.path, tc.token)
			require.Equal(t, tc.code, res.code)
			require.NotContains(t, res.attrs, "krill.auth.door")
			requireNoSecrets(t, res.raw, tc.token)
		})
	}
}
