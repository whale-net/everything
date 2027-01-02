package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/pages"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const (
	devTokenTestSessionSecret = "dev-token-forwarding-test-secret"
	devTokenTestSessionName   = "leaflab-ui-devtoken-test"
)

// devTokenForwardingBackend records the authorization metadata of each call
// it receives. Unimplemented methods return codes.Unimplemented.
type devTokenForwardingBackend struct {
	leaflabapipb.UnimplementedLeafLabAPIServer
	mu    sync.Mutex
	authz []string
}

func (b *devTokenForwardingBackend) record(ctx context.Context) {
	md, _ := metadata.FromIncomingContext(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.authz = append(b.authz, strings.Join(md.Get("authorization"), ","))
}

func (b *devTokenForwardingBackend) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.authz...)
}

func (b *devTokenForwardingBackend) ListBoardsWithState(ctx context.Context, _ *leaflabapipb.ListBoardsWithStateRequest) (*leaflabapipb.ListBoardsWithStateResponse, error) {
	b.record(ctx)
	return &leaflabapipb.ListBoardsWithStateResponse{}, nil
}

func (b *devTokenForwardingBackend) GetBoardDetail(ctx context.Context, _ *leaflabapipb.GetBoardDetailRequest) (*leaflabapipb.GetBoardDetailResponse, error) {
	b.record(ctx)
	return nil, status.Error(codes.Unimplemented, "not faked")
}

// newDevTokenForwardingClient serves backend over bufconn and dials it the way
// the UI does in production: the real NewUserTokenDialOption for mode.
func newDevTokenForwardingClient(t *testing.T, backend leaflabapipb.LeafLabAPIServer, mode grpcauth.AuthMode) *LeafLabClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	leaflabapipb.RegisterLeafLabAPIServer(gs, backend)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///dev-token-forwarding",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpcauth.NewUserTokenDialOption(mode),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &LeafLabClient{api: leaflabapipb.NewLeafLabAPIClient(conn)}
}

// newDevTokenNoneApp wires the real routes with an AUTH_MODE=none authenticator.
func newDevTokenNoneApp(t *testing.T, backend *devTokenForwardingBackend) (*App, *http.ServeMux) {
	t.Helper()
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: devTokenTestSessionSecret,
		SessionName:   devTokenTestSessionName,
		DevUsers:      devUsers(),
	})
	require.NoError(t, err)
	app := &App{
		config: &Config{AuthMode: "none"},
		auth:   authn,
		api:    newDevTokenForwardingClient(t, backend, grpcauth.AuthModeNone),
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return app, mux
}

// newDevTokenOIDCApp wires the real routes with an OIDC authenticator whose
// issuer is a local discovery stub; no network access is needed.
func newDevTokenOIDCApp(t *testing.T, backend *devTokenForwardingBackend) (*App, *http.ServeMux) {
	t.Helper()
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 issuer.URL,
			"authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint":         issuer.URL + "/token",
			"jwks_uri":               issuer.URL + "/jwks",
		})
	}))
	t.Cleanup(issuer.Close)

	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:             htmxauth.AuthModeOIDC,
		SessionSecret:    devTokenTestSessionSecret,
		SessionName:      devTokenTestSessionName,
		OIDCIssuer:       issuer.URL,
		OIDCClientID:     "ui",
		OIDCClientSecret: "secret",
		OIDCRedirectURL:  "http://ui.test/auth/callback",
	})
	require.NoError(t, err)
	app := &App{
		config: &Config{AuthMode: "oidc", OIDCIssuer: issuer.URL},
		auth:   authn,
		api:    newDevTokenForwardingClient(t, backend, grpcauth.AuthModeOIDC),
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return app, mux
}

// devTokenSessionCookie signs in a session carrying a real access token, as
// the OIDC callback would leave it.
func devTokenSessionCookie(t *testing.T) *http.Cookie {
	t.Helper()
	sm := htmxauth.NewSessionManager(devTokenTestSessionSecret, devTokenTestSessionName)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	session, err := sm.GetSession(req)
	require.NoError(t, err)
	session.Values["authenticated"] = true
	session.Values["sub"] = "devtoken-user"
	session.Values["preferred_username"] = "devtoken-user"
	session.Values["access_token"] = "real-session-access-token"
	require.NoError(t, session.Save(req, rec))
	cookies := rec.Result().Cookies()
	require.NotEmpty(t, cookies)
	return cookies[0]
}

// TestDevTokenForwarding_AuthModeNone_RoutesSendNoAuthorization: in
// AUTH_MODE=none the placeholder "dev-token" must never reach leaflab-api, so a
// page route's gRPC call carries no authorization metadata.
func TestDevTokenForwarding_AuthModeNone_RoutesSendNoAuthorization(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	_, mux := newDevTokenNoneApp(t, backend)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boards", nil))

	require.Equal(t, http.StatusOK, rec.Code, "GET /boards body: %s", rec.Body.String())
	require.Equal(t, []string{""}, backend.seen(), "leaflab-api must receive no authorization metadata in AUTH_MODE=none")
}

// TestDevTokenForwarding_AuthModeNone_LivePathSendsNoAuthorization covers the
// SSE per-delivery load (renderBoardLive -> ReacquireGRPCContext).
func TestDevTokenForwarding_AuthModeNone_LivePathSendsNoAuthorization(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	app, _ := newDevTokenNoneApp(t, backend)

	req := httptest.NewRequest(http.MethodGet, "/boards/7/events", nil)
	_, _ = app.renderBoardLive(req, func() {}, 7, pages.TabOverview)

	require.Equal(t, []string{""}, backend.seen(), "live delivery must send no authorization metadata in AUTH_MODE=none")
}

// TestDevTokenForwarding_OIDC_AttachesSessionToken: OIDC behaviour is unchanged,
// so the signed-in session's access token is still forwarded on both paths.
func TestDevTokenForwarding_OIDC_AttachesSessionToken(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	app, mux := newDevTokenOIDCApp(t, backend)
	cookie := devTokenSessionCookie(t)

	req := httptest.NewRequest(http.MethodGet, "/boards", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "GET /boards body: %s", rec.Body.String())

	liveReq := httptest.NewRequest(http.MethodGet, "/boards/7/events", nil)
	liveReq.AddCookie(cookie)
	_, _ = app.renderBoardLive(liveReq, func() {}, 7, pages.TabOverview)

	require.Equal(t, []string{"Bearer real-session-access-token", "Bearer real-session-access-token"}, backend.seen())
}

// TestDevTokenForwarding_OIDC_SignedOutStillRedirects: without a session the
// protected route redirects to sign-in and never calls the API.
func TestDevTokenForwarding_OIDC_SignedOutStillRedirects(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	_, mux := newDevTokenOIDCApp(t, backend)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boards", nil))

	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/auth/login"))
	require.Empty(t, backend.seen())
}

// TestDevTokenForwarding_AuthModeNone_DevUserSelectsBearer: selecting the
// non-default dev user (?dev_user=friend or the htmxauth_dev_user cookie) must
// attach the dev bearer naming that subject on both the route and SSE paths.
func TestDevTokenForwarding_AuthModeNone_DevUserSelectsBearer(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	app, mux := newDevTokenNoneApp(t, backend)

	req := httptest.NewRequest(http.MethodGet, "/boards", nil)
	req.AddCookie(&http.Cookie{Name: "htmxauth_dev_user", Value: "friend"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "GET /boards body: %s", rec.Body.String())

	liveReq := httptest.NewRequest(http.MethodGet, "/boards/7/events", nil)
	liveReq.AddCookie(&http.Cookie{Name: "htmxauth_dev_user", Value: "friend"})
	_, _ = app.renderBoardLive(liveReq, func() {}, 7, pages.TabOverview)

	want := "Bearer htmxauth-dev:ZGV2LWZyaWVuZA" // base64url("dev-friend")
	require.Equal(t, []string{want, want}, backend.seen(),
		"selected dev user must be named by a dev bearer on route and SSE calls")
}

// TestDevTokenForwarding_AuthModeNone_QuerySelectsBearer: ?dev_user=friend is
// equivalent to the cookie.
func TestDevTokenForwarding_AuthModeNone_QuerySelectsBearer(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	_, mux := newDevTokenNoneApp(t, backend)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boards?dev_user=friend", nil))
	require.Equal(t, http.StatusOK, rec.Code, "GET /boards body: %s", rec.Body.String())
	require.Equal(t, []string{"Bearer htmxauth-dev:ZGV2LWZyaWVuZA"}, backend.seen())
}

// TestDevTokenForwarding_OIDC_IgnoresDevUser: a dev_user selection is ignored
// under OIDC, so no dev bearer is ever attached.
func TestDevTokenForwarding_OIDC_IgnoresDevUser(t *testing.T) {
	backend := &devTokenForwardingBackend{}
	_, mux := newDevTokenOIDCApp(t, backend)

	req := httptest.NewRequest(http.MethodGet, "/boards?dev_user=friend", nil)
	req.AddCookie(&http.Cookie{Name: "htmxauth_dev_user", Value: "friend"})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Empty(t, backend.seen(), "OIDC must not send a dev bearer")
}
