package main

// A whagent session's agent must not be able to write definitions: the
// persona credential worker sends to mcp is forwarded to api, which trusts
// only the Keycloak issuer. Drives worker's real Dispatch through mcp's real
// HTTP handler into api's real interceptor chain and handlers. The store is
// nil, so any write that reached it would panic.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	"github.com/whale-net/everything/whagent_net/api/handlers"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/mcp/server"
	"github.com/whale-net/everything/whagent_net/mcp/tools"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	workertools "github.com/whale-net/everything/whagent_net/worker/tools"
)

const (
	testAdminRole = "whagent-admin"
	testAdminSub  = "admin-user"
)

// fakeKeycloak serves OIDC discovery and JWKS, and signs admin tokens.
func fakeKeycloak(t *testing.T) (issuer string, adminToken func() string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/jwks" {
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
				{Key: &key.PublicKey, KeyID: "kc", Algorithm: "RS256", Use: "sig"},
			}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": srv.URL, "jwks_uri": srv.URL + "/jwks",
			"authorization_endpoint": srv.URL + "/auth", "token_endpoint": srv.URL + "/token",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	t.Cleanup(srv.Close)

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithHeader("kid", "kc"))
	require.NoError(t, err)
	return srv.URL, func() string {
		tok, err := jwt.Signed(signer).Claims(map[string]any{
			"iss": srv.URL, "sub": testAdminSub, "aud": "whagent-net-api",
			"exp":          time.Now().Add(time.Hour).Unix(),
			"realm_access": map[string]any{"roles": []string{testAdminRole}},
		}).Serialize()
		require.NoError(t, err)
		return tok
	}
}

// startAPI serves the real SessionService behind api/main.go's auth chain and
// counts the calls that get past authentication.
func startAPI(t *testing.T, issuer string) (addr string, authenticated *atomic.Int32) {
	t.Helper()
	ctx := context.Background()
	unaryAuth, _, err := grpcauth.NewServerInterceptors(ctx, grpcauth.ServerConfig{
		Mode: grpcauth.AuthModeOIDC, IssuerURL: issuer, ClientID: "whagent-net-api",
	})
	require.NoError(t, err)
	svc := handlers.NewSessionServer(ctx, nil, issuer, nil, "", nil, nil, nil)
	svc.SetAgentAdminRole(testAdminRole)

	authenticated = &atomic.Int32{}
	count := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		authenticated.Add(1)
		return next(ctx, req)
	}
	grpcServer := grpc.NewServer(grpc.ChainUnaryInterceptor(unaryAuth, handlers.RequireClaimsUnaryInterceptor, count))
	pb.RegisterSessionServiceServer(grpcServer, svc)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(grpcServer.Stop)
	return listener.Addr().String(), authenticated
}

// startMCP serves every definition tool over mcp's real HTTP handler.
func startMCP(t *testing.T, apiAddr string) string {
	t.Helper()
	// grpcclient guesses TLS from ":443" in the address, which a random port
	// (e.g. :44321) can contain.
	t.Setenv("GRPC_USE_TLS", "false")
	conn, err := grpcclient.NewClient(context.Background(), apiAddr, grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := pb.NewSessionServiceClient(conn.GetConnection())

	srv := server.New()
	tools.RegisterCreateAgent(srv, client, nil)
	tools.RegisterUpdateAgent(srv, client, nil)
	tools.RegisterRetireAgent(srv, client, nil)
	tools.RegisterCreateModelDefinition(srv, client, nil)
	tools.RegisterUpdateModelDefinition(srv, client, nil)
	tools.RegisterRetireModelDefinition(srv, client, nil)

	httpServer := httptest.NewServer(server.NewHTTPHandler(srv, nil, server.ResourceMetadataConfig{}))
	t.Cleanup(httpServer.Close)
	return httpServer.URL
}

func personaIssuer(t *testing.T, iss string) *persona.Issuer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	keys, err := persona.LoadKeySet(persona.KeySetEnvConfig{
		Issuer: iss, ActiveKeyID: "kc",
		ActivePrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	require.NoError(t, err)
	return persona.NewIssuer(keys.ActiveSigner())
}

var definitionWrites = map[string]string{
	"create_agent":            `{"agent_id":"a","model":"vendor/model"}`,
	"update_agent":            `{"agent_id":"a","model":"vendor/model"}`,
	"retire_agent":            `{"agent_id":"a"}`,
	"create_model_definition": `{"name":"n","model":"vendor/model"}`,
	"update_model_definition": `{"id":"6f1f4c1e-8a57-4f7b-9c55-0d0a3a3f3b11","model":"vendor/model"}`,
	"retire_model_definition": `{"id":"6f1f4c1e-8a57-4f7b-9c55-0d0a3a3f3b11"}`,
}

func TestSessionAgentCannotWriteDefinitions(t *testing.T) {
	keycloak, adminToken := fakeKeycloak(t)
	apiAddr, authenticated := startAPI(t, keycloak)
	mcpURL := startMCP(t, apiAddr)

	// The session acts on behalf of a real admin.
	sess := &session.Session{
		SessionID:  uuid.New(),
		Subject:    session.Subject{Iss: keycloak, Sub: testAdminSub, Kind: session.SubjectKindHuman},
		OnBehalfOf: session.Subject{Iss: keycloak, Sub: testAdminSub, Kind: session.SubjectKindHuman},
	}

	// Positive control: that admin's own Keycloak token passes this same
	// path, up to argument validation (which follows the role check).
	cs, err := workertools.Connect(context.Background(), mcpURL, adminToken())
	require.NoError(t, err)
	defer cs.Close()
	res, err := workertools.CallTool(context.Background(), cs, "create_model_definition", map[string]any{"name": "", "model": ""})
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.EqualValues(t, 1, authenticated.Load())
	authenticated.Store(0)

	// A persona issuer configured with the Keycloak issuer string is still
	// refused: api checks the signature against Keycloak's keys.
	for _, iss := range []string{"whagent-net", keycloak} {
		dispatcher := &workertools.Dispatcher{Issuer: personaIssuer(t, iss)}
		for name, args := range definitionWrites {
			for _, allowed := range [][]string{nil, {name}} {
				got, err := dispatcher.Dispatch(context.Background(), workertools.DispatchInput{
					Session: sess,
					AgentID: "session-agent",
					ToolSet: []session.ToolServerRef{{ServerURL: mcpURL, AllowedTools: allowed}},
					Call:    llm.ToolCall{ID: "call", Name: name, Arguments: args},
				})

				require.NoError(t, err, name)
				assert.True(t, got.IsError, name)
				// "invalid token": api saw the persona credential and rejected it.
				assert.Contains(t, got.Content, "Unauthenticated: invalid token", name)
			}
		}
	}
	assert.Zero(t, authenticated.Load(), "no persona call may get past api's authentication")
}
