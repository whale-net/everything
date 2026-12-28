package authdoor

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
)

const (
	doorMCPToken  = "door-mcp-raw-token"
	doorTokenHash = "door-mcp-token-hash"
	doorDevToken  = "door-dev-raw-token"
	doorName      = "door.caller@example.com"
)

var doorCredentialID = uuid.MustParse("11111111-2222-3333-4444-555555555555")

// doorStore accepts doorMCPToken as a credential with the given persona.
type doorStore struct {
	auth.CredentialStore
	persona server.Persona
}

func (s doorStore) Verify(_ context.Context, raw string) (string, auth.Credential, error) {
	if raw != doorMCPToken {
		return "", auth.Credential{}, auth.ErrInvalidCredential
	}
	return issuer + "|door-sub", auth.Credential{
		ID: doorCredentialID, Identity: issuer + "|door-sub", TokenHash: doorTokenHash,
		Persona: string(s.persona), Name: doorName,
	}, nil
}

type doorResult struct {
	code   int
	caller Caller
	attrs  map[string]string
	logs   []map[string]any
	raw    string // everything logged or recorded on spans
}

// serveDoor runs one request through the same handler stack as the api binary.
func serveDoor(t *testing.T, persona server.Persona, method, path, token string) doorResult {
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
		Credentials: doorStore{persona: persona},
		OIDC: fakeOIDC{claims: &grpcauth.Claims{
			Issuer: issuer, Subject: "door-sub", Roles: []string{"op"},
		}},
		OIDCIssuer: issuer,
		Roles:      server.RoleConfig{OperatorRole: "op"},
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
	for _, secret := range []string{token, doorTokenHash, doorName, "door-sub"} {
		if secret != "" {
			require.NotContains(t, raw, secret)
		}
	}
}

func TestDoorRecordedForEachAcceptedType(t *testing.T) {
	for _, tc := range []struct {
		token  string
		door   Door
		credID uuid.UUID
	}{
		{doorMCPToken, "mcp_credential", doorCredentialID},
		{jwt(issuer), "oidc", uuid.Nil},
		{doorDevToken, "dev_token", uuid.Nil},
	} {
		t.Run(string(tc.door), func(t *testing.T) {
			res := serveDoor(t, server.PersonaSwarmOperator, "GET", "/products/secret-path-id", tc.token)
			require.Equal(t, 200, res.code)
			require.Equal(t, string(tc.door), res.attrs["krill.auth.door"])
			require.Equal(t, tc.door, res.caller.Door)
			require.Equal(t, tc.credID, res.caller.CredentialID)
			requireNoSecrets(t, res.raw, tc.token)
			if tc.door != DoorMCPCredential {
				require.Empty(t, res.logs)
			}
		})
	}
}

func TestMCPCredentialLogsOneStructuredInfoLine(t *testing.T) {
	for _, tc := range []struct {
		method, path, route string
		code                int
	}{
		{"GET", "/products/abc", "GET /products/{id}", 200},
		{"POST", "/products", "POST /products", 200},
		{"GET", "/nope", "unmatched", 404},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			res := serveDoor(t, server.PersonaSwarmOperator, tc.method, tc.path, doorMCPToken)
			require.Equal(t, tc.code, res.code)
			require.Len(t, res.logs, 1)
			line := res.logs[0]
			require.Equal(t, "INFO", line["severity"])
			// Literal, not the constant: ENV.md's query matches this text.
			require.Equal(t, "api call accepted with mcp credential", line["message"])
			require.Equal(t, doorCredentialID.String(), line["credential_id"])
			require.Equal(t, tc.method, line["method"])
			require.Equal(t, tc.route, line["route"])
			require.NotEmpty(t, line["trace_id"])
			requireNoSecrets(t, res.raw, doorMCPToken)
		})
	}
}

func TestRefusedCallsAndProbesRecordNoDoor(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, token string
		persona                   server.Persona
		code                      int
	}{
		{"no token", "GET", "/products/x", "", server.PersonaSwarmOperator, 401},
		{"unknown token", "GET", "/products/x", "door-unknown-token", server.PersonaSwarmOperator, 401},
		{"no persona", "GET", "/products/x", doorMCPToken, "", 403},
		{"reader write", "POST", "/products", doorMCPToken, server.PersonaReader, 403},
		{"probe", "GET", "/healthz", doorMCPToken, server.PersonaSwarmOperator, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := serveDoor(t, tc.persona, tc.method, tc.path, tc.token)
			require.Equal(t, tc.code, res.code)
			require.NotContains(t, res.attrs, "krill.auth.door")
			for _, line := range res.logs {
				require.NotEqual(t, mcpAcceptedMessage, line["message"])
			}
			requireNoSecrets(t, res.raw, tc.token)
		})
	}
}
