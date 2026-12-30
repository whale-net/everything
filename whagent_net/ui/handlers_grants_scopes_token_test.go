package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gorilla/sessions"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantindex"
	"github.com/whale-net/everything/whagent_net/delegatedgrant"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

// scopeTokenServer records the authorization metadata of each scope listing.
type scopeTokenServer struct {
	whagentpb.UnimplementedSessionServiceServer

	mu          sync.Mutex
	authHeaders []string
}

func (s *scopeTokenServer) ListAgentDefinitionScopes(ctx context.Context, _ *whagentpb.ListAgentDefinitionScopesRequest) (*whagentpb.ListAgentDefinitionScopesResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authHeaders = append(s.authHeaders, md.Get("authorization")...)
	return &whagentpb.ListAgentDefinitionScopesResponse{Scopes: []string{"whagent_net"}}, nil
}

// newEmptyGrantIndex returns a real *grantindex.Index over an in-process
// stand-in for Postgres that answers every query with zero rows.
func newEmptyGrantIndex(t *testing.T) *grantindex.Index {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = lis.Close() })

	serve := func(conn net.Conn) {
		defer conn.Close()
		backend := pgproto3.NewBackend(conn, conn)
		if _, err := backend.ReceiveStartupMessage(); err != nil {
			return
		}
		backend.Send(&pgproto3.AuthenticationOk{})
		backend.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
		backend.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		for backend.Flush() == nil {
			msg, err := backend.Receive()
			if err != nil {
				return
			}
			if _, ok := msg.(*pgproto3.Query); !ok {
				return
			}
			backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 0")})
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		}
	}
	go func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()

	pool, err := pgxpool.New(context.Background(), "postgres://test@"+lis.Addr().String()+"/test?sslmode=disable&default_query_exec_mode=simple_protocol")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	index, err := grantindex.New(pool, grantindex.Config{})
	require.NoError(t, err)
	return index
}

// TestGrantsRoute_ListsScopesWithSignedInUsersToken goes through setupRoutes,
// so it covers the route's own wrapping: `api` rejects a scope listing that
// carries no user token, which leaves /grants with nothing to consent to.
func TestGrantsRoute_ListsScopesWithSignedInUsersToken(t *testing.T) {
	fake := &scopeTokenServer{}
	lis := bufconn.Listen(bufSize)
	grpcServer := grpc.NewServer()
	whagentpb.RegisterSessionServiceServer(grpcServer, fake)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	client, err := NewSessionClient(context.Background(), "passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC))
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	app := &App{
		auth:        newTestOIDCAuthenticator(t),
		mcpProvider: newTestMCPProvider(t),
		session:     client,
		grant:       delegatedgrant.Components{Store: grpcauth.NewFakeStore(), Index: newEmptyGrantIndex(t)},
		oidcIssuer:  testIssuer,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)

	// A signed-in cookie session, keyed like newTestOIDCAuthenticator's.
	const userToken = "signed-in-users-access-token"
	store := sessions.NewCookieStore([]byte("test-secret-that-is-at-least-32-bytes-long")[:32])
	signIn := httptest.NewRequest(http.MethodGet, "/grants", nil)
	session, err := store.New(signIn, "whagent_net_ui_guard_test_session")
	require.NoError(t, err)
	session.Values["authenticated"] = true
	session.Values["sub"] = "operator-a"
	session.Values["access_token"] = userToken
	cookies := httptest.NewRecorder()
	require.NoError(t, session.Save(signIn, cookies))

	req := httptest.NewRequest(http.MethodGet, "/grants", nil)
	for _, c := range cookies.Result().Cookies() {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{"Bearer " + userToken}, fake.authHeaders)
	assert.Contains(t, w.Body.String(), "Available grants")
	assert.Contains(t, w.Body.String(), "/mcp/consent?scope=whagent_net")
}
