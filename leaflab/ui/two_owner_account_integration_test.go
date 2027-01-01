//go:build integration

// Two-owner checks for the account group (NFR dc293be4, 28336ebb, 7b8eb3b6):
// credential pages, credential actions, sign-in user record, and
// GET /api/v1/export on a real Postgres. Web routes run as the none-mode
// dev user (owner B); owner A is seeded directly into the store because a web
// session cannot switch identity. See handlers_apitokens_integration_test.go.
package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcauth/grantflow"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

const accountOwnerA = "account-owner-a"

// accountTwoOwnerEnv is the real-store web stack: store, mux and pool.
type accountTwoOwnerEnv struct {
	pool  *pgxpool.Pool
	store *apitoken.Store
	app   *App
	mux   *http.ServeMux
}

func newAccountTwoOwnerEnv(t *testing.T) *accountTwoOwnerEnv {
	t.Helper()
	pool := newLeafLabTestPool(t)
	store, err := apitoken.NewStore(context.Background(), pool)
	require.NoError(t, err)
	authn, err := htmxauth.NewAuthenticator(context.Background(), htmxauth.Config{
		Mode:          htmxauth.AuthModeNone,
		SessionSecret: "account-two-owner-secret",
		SessionName:   "leaflab-ui-account-two-owner",
	})
	require.NoError(t, err)
	app := &App{
		config:       &Config{AuthMode: "none"},
		auth:         authn,
		pool:         pool,
		apiTokens:    store,
		changeAccess: store,
	}
	mux := http.NewServeMux()
	app.setupRoutes(mux)
	return &accountTwoOwnerEnv{pool: pool, store: store, app: app, mux: mux}
}

// seedAccountCredential mints a credential for identity with the given origin
// and returns its raw value and id.
func seedAccountCredential(t *testing.T, env *accountTwoOwnerEnv, identity, name, origin string) (string, uuid.UUID) {
	t.Helper()
	raw, cred, err := env.store.MintNamed(context.Background(), identity, name)
	require.NoError(t, err)
	_, err = env.pool.Exec(context.Background(), "UPDATE leaflab_api_token SET origin = NULLIF($1, '') WHERE id = $2", origin, cred.ID)
	require.NoError(t, err)
	return raw, cred.ID
}

func postAccountForm(t *testing.T, env *accountTwoOwnerEnv, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	return rec
}

func getAccountPage(t *testing.T, env *accountTwoOwnerEnv, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// Each credential page lists only the caller's live credentials of its kind.
func TestAccountTwoOwner_CredentialPagesShowOnlyCallerCredentials(t *testing.T) {
	env := newAccountTwoOwnerEnv(t)
	seedAccountCredential(t, env, accountOwnerA, "a-tokens-page", apitoken.OriginTokensPage)
	seedAccountCredential(t, env, accountOwnerA, "a-agent", apitoken.OriginSignIn)
	seedAccountCredential(t, env, accountOwnerA, "a-notebook", apitoken.OriginNamed)
	seedAccountCredential(t, env, realStoreDevSub, "b-tokens-page", apitoken.OriginTokensPage)
	seedAccountCredential(t, env, realStoreDevSub, "b-agent", apitoken.OriginSignIn)
	seedAccountCredential(t, env, realStoreDevSub, "b-notebook", apitoken.OriginNamed)

	for path, own := range map[string]string{"/tokens": "b-tokens-page", "/agents": "b-agent", "/notebooks": "b-notebook"} {
		rec := getAccountPage(t, env, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), own, path)
		for _, foreign := range []string{"a-tokens-page", "a-agent", "a-notebook"} {
			assert.NotContains(t, rec.Body.String(), foreign, path)
		}
	}
}

// Owner B's form posts against owner A's credential ids change nothing.
func TestAccountTwoOwner_ForeignCredentialActionsChangeNothing(t *testing.T) {
	ctx := context.Background()
	env := newAccountTwoOwnerEnv(t)

	tokRaw, tokCred, err := env.store.MintTokensPage(ctx, accountOwnerA, "a-tok", true)
	require.NoError(t, err)
	tokID := tokCred.ID
	agentRaw, agentID := seedAccountCredential(t, env, accountOwnerA, "a-agent", apitoken.OriginSignIn)
	nbRaw, nbID := seedAccountCredential(t, env, accountOwnerA, "a-nb", apitoken.OriginNamed)
	require.NoError(t, env.store.GrantChangeAccess(ctx, agentID, accountOwnerA))

	postAccountForm(t, env, "/tokens/"+tokID.String()+"/revoke")
	postAccountForm(t, env, "/tokens/"+tokID.String()+"/change-access/withdraw")
	postAccountForm(t, env, "/agents/"+agentID.String()+"/revoke")
	postAccountForm(t, env, "/agents/"+agentID.String()+"/change-access/withdraw")
	postAccountForm(t, env, "/notebooks/"+nbID.String()+"/revoke")

	for name, raw := range map[string]string{"token": tokRaw, "agent": agentRaw, "notebook": nbRaw} {
		_, _, err := env.store.Verify(ctx, raw)
		assert.NoError(t, err, "owner A's %s still verifies after owner B's posts", name)
	}
	ok, err := env.store.HasChangeAccess(ctx, tokID)
	require.NoError(t, err)
	assert.True(t, ok, "owner A's token keeps change access")
	ok, err = env.store.HasChangeAccess(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, ok, "owner A's agent keeps change access")

	// A grant from owner B on an agent of A's that has no change access stays withdrawn.
	_, ungrantedID := seedAccountCredential(t, env, accountOwnerA, "a-agent-2", apitoken.OriginSignIn)
	postAccountForm(t, env, "/agents/"+ungrantedID.String()+"/change-access/grant")
	ok, err = env.store.HasChangeAccess(ctx, ungrantedID)
	require.NoError(t, err)
	assert.False(t, ok, "owner B cannot grant change access on owner A's agent")

	// Positive control: the same route works on owner B's own credential.
	bRaw, bID := seedAccountCredential(t, env, realStoreDevSub, "b-tok", apitoken.OriginTokensPage)
	rec := postAccountForm(t, env, "/tokens/"+bID.String()+"/revoke")
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	_, _, err = env.store.Verify(ctx, bRaw)
	assert.Error(t, err, "owner B's own revoked token stops verifying")
}

// A sign-in creates the leaflab_user row; only the first user ever is admin.
func TestAccountTwoOwner_SignInCreatesUserAndOnlyFirstIsAdmin(t *testing.T) {
	ctx := context.Background()
	env := newAccountTwoOwnerEnv(t)

	require.NoError(t, env.app.upsertLeafLabUser(ctx, &htmxauth.UserInfo{Sub: accountOwnerA, PreferredUsername: "a"}))
	require.NoError(t, env.app.upsertLeafLabUser(ctx, &htmxauth.UserInfo{Sub: realStoreDevSub, PreferredUsername: "b"}))
	require.NoError(t, env.app.upsertLeafLabUser(ctx, &htmxauth.UserInfo{Sub: accountOwnerA, PreferredUsername: "a"}))

	rows, err := env.pool.Query(ctx, `
		SELECT u.oidc_sub, r.role
		FROM leaflab_user u
		JOIN leaflab_user_role r ON r.leaflab_user_id = u.leaflab_user_id AND r.valid_to IS NULL`)
	require.NoError(t, err)
	defer rows.Close()
	admins := map[string]bool{}
	for rows.Next() {
		var sub, role string
		require.NoError(t, rows.Scan(&sub, &role))
		if role == adminRole {
			admins[sub] = true
		}
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]bool{accountOwnerA: true}, admins, "only the first sign-in is admin")

	var users int
	require.NoError(t, env.pool.QueryRow(ctx, `SELECT count(*) FROM leaflab_user`).Scan(&users))
	assert.Equal(t, 2, users, "each distinct sign-in has one user row")
}

// accountTwoOwnerTokenPrefix marks the grant token the stand-in exchanger hands
// the export route; the fake backend reads the caller back out of it.
const accountTwoOwnerTokenPrefix = "account-two-owner-token:"

// accountTwoOwnerExchanger hands each credential owner a grant token naming them.
type accountTwoOwnerExchanger struct{}

func (accountTwoOwnerExchanger) Exchange(_ context.Context, subject string) (string, *grpcauth.Claims, error) {
	return accountTwoOwnerTokenPrefix + subject, &grpcauth.Claims{Subject: subject}, nil
}

// accountTwoOwnerCaller returns the subject named by an authorization header.
// As on the real API under AUTH_MODE=none, no header means the dev user and
// any bearer other than the exchanger's grant token is refused.
func accountTwoOwnerCaller(header string) string {
	if header == "" {
		return realStoreDevSub
	}
	if i := strings.Index(header, accountTwoOwnerTokenPrefix); i >= 0 {
		return strings.TrimSpace(header[i+len(accountTwoOwnerTokenPrefix):])
	}
	return ""
}

// accountTwoOwnerBackend models the API's ownership rules for the export and
// settings routes: a caller reads only its own sensors and its own zone.
type accountTwoOwnerBackend struct {
	leaflabapipb.UnimplementedLeafLabAPIServer
	mu          sync.Mutex
	zones       map[string]string
	sensorOwner map[int64]string
	// rows holds each sensor's CSV data lines, without the header.
	rows        map[int64][]string
	exportCalls int
}

func (b *accountTwoOwnerBackend) caller(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	header := ""
	if vals := md.Get("authorization"); len(vals) > 0 {
		header = vals[0]
	}
	return accountTwoOwnerCaller(header)
}

func (b *accountTwoOwnerBackend) zone(sub string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.zones[sub]
}

func (b *accountTwoOwnerBackend) exports() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exportCalls
}

func (b *accountTwoOwnerBackend) GetUserSettings(ctx context.Context, _ *leaflabapipb.GetUserSettingsRequest) (*leaflabapipb.GetUserSettingsResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sub := b.caller(ctx)
	if sub == "" {
		return nil, status.Error(codes.Unauthenticated, "no caller")
	}
	return &leaflabapipb.GetUserSettingsResponse{TimeZone: b.zones[sub]}, nil
}

func (b *accountTwoOwnerBackend) SetUserTimeZone(ctx context.Context, req *leaflabapipb.SetUserTimeZoneRequest) (*leaflabapipb.SetUserTimeZoneResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sub := b.caller(ctx)
	if sub == "" {
		return nil, status.Error(codes.Unauthenticated, "no caller")
	}
	b.zones[sub] = req.GetTimeZone()
	return &leaflabapipb.SetUserTimeZoneResponse{}, nil
}

func (b *accountTwoOwnerBackend) ExportReadings(req *leaflabapipb.ExportReadingsRequest, stream leaflabapipb.LeafLabAPI_ExportReadingsServer) error {
	b.mu.Lock()
	b.exportCalls++
	sub := b.caller(stream.Context())
	if sub == "" {
		b.mu.Unlock()
		return status.Error(codes.Unauthenticated, "no caller")
	}
	ids := req.GetFilter().GetSensorIds()
	for _, id := range ids {
		if b.sensorOwner[id] != sub {
			b.mu.Unlock()
			return status.Errorf(codes.NotFound, "sensor %d not found", id)
		}
	}
	var sb strings.Builder
	sb.WriteString("recorded_at,value,sensor_id\n")
	count := 0
	for _, id := range ids {
		for _, line := range b.rows[id] {
			sb.WriteString(line + "\n")
			count++
		}
	}
	b.mu.Unlock()
	return stream.Send(&leaflabapipb.ExportReadingsChunk{
		Start:    req.GetFrom(),
		End:      req.GetTo(),
		Zone:     "UTC",
		Payload:  []byte(sb.String()),
		RowCount: int64(count),
	})
}

// newAccountTwoOwnerAPI serves backend over bufconn and returns a LeafLabClient
// dialled the way the UI dials the API (user token per call).
func newAccountTwoOwnerAPI(t *testing.T, backend *accountTwoOwnerBackend) *LeafLabClient {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	leaflabapipb.RegisterLeafLabAPIServer(gs, backend)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///account-two-owner",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpcauth.NewUserTokenDialOption(grpcauth.AuthModeNone),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &LeafLabClient{api: leaflabapipb.NewLeafLabAPIClient(conn)}
}

// Owner B's notebook and tokens-page credentials export only B's rows, a
// foreign sensor id is a 404, and an agent sign-in credential is refused
// before the API is called.
func TestAccountTwoOwner_ExportReturnsOnlyCallerRows(t *testing.T) {
	ctx := context.Background()
	env := newAccountTwoOwnerEnv(t)
	backend := &accountTwoOwnerBackend{
		sensorOwner: map[int64]string{1: accountOwnerA, 2: realStoreDevSub},
		rows: map[int64][]string{
			1: {"2026-12-29T09:30:00Z,a-only-reading,1"},
			2: {"2026-12-29T09:45:00Z,b-only-reading,2"},
		},
	}
	env.app.api = newAccountTwoOwnerAPI(t, backend)
	env.app.exportExchanger = accountTwoOwnerExchanger{}

	bNotebook, _, err := env.store.MintNamed(ctx, realStoreDevSub, "b-notebook")
	require.NoError(t, err)
	aNotebook, _, err := env.store.MintNamed(ctx, accountOwnerA, "a-notebook")
	require.NoError(t, err)
	bTokensPage, _, err := env.store.MintTokensPage(ctx, realStoreDevSub, "b-tokens-page", false)
	require.NoError(t, err)
	bAgent, _, err := env.store.Mint(ctx, realStoreDevSub)
	require.NoError(t, err)

	get := func(bearer, sensorID string) *httptest.ResponseRecorder {
		t.Helper()
		target := "/api/v1/export?format=csv&sensor_id=" + sensorID +
			"&from=2026-12-29T09:00:00Z&to=2026-12-29T11:00:00Z"
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		env.mux.ServeHTTP(rec, req)
		return rec
	}

	for name, bearer := range map[string]string{"notebook": bNotebook, "tokens-page": bTokensPage} {
		rec := get(bearer, "2")
		require.Equal(t, http.StatusOK, rec.Code, name)
		assert.Contains(t, rec.Body.String(), "b-only-reading", name)
		assert.NotContains(t, rec.Body.String(), "a-only-reading", name)

		rec = get(bearer, "1")
		assert.Equal(t, http.StatusNotFound, rec.Code, name+" naming owner A's sensor")
		assert.NotContains(t, rec.Body.String(), "a-only-reading", name)
	}

	rec := get(aNotebook, "2")
	assert.Equal(t, http.StatusNotFound, rec.Code, "owner A's notebook naming owner B's sensor")
	assert.NotContains(t, rec.Body.String(), "b-only-reading")

	calls := backend.exports()
	rec = get(bAgent, "2")
	assert.Equal(t, http.StatusForbidden, rec.Code, "agent sign-in credential")
	assert.Equal(t, calls, backend.exports(), "agent credential must not reach the API")
}

// GET /settings shows only the caller's zone and POST /settings/time-zone
// changes only the caller's zone.
func TestAccountTwoOwner_SettingsReadAndWriteOnlyCallerZone(t *testing.T) {
	env := newAccountTwoOwnerEnv(t)
	backend := &accountTwoOwnerBackend{zones: map[string]string{
		realStoreDevSub: "Pacific/Chatham",
		accountOwnerA:   "Pacific/Kiritimati",
	}}
	env.app.api = newAccountTwoOwnerAPI(t, backend)

	rec := getAccountPage(t, env, "/settings")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Pacific/Chatham")
	assert.NotContains(t, rec.Body.String(), "Pacific/Kiritimati", "owner A's zone must not render")

	req := httptest.NewRequest(http.MethodPost, "/settings/time-zone", strings.NewReader("time_zone=Asia/Kolkata"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	env.mux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/settings?saved=1", rec.Header().Get("Location"))

	assert.Equal(t, "Asia/Kolkata", backend.zone(realStoreDevSub), "caller's zone changes")
	assert.Equal(t, "Pacific/Kiritimati", backend.zone(accountOwnerA), "owner A's zone is untouched")
}

// The public sign-in protocol endpoints and the consent callback answer
// without any LeafLab data about owner A, even when A has credentials.
func TestAccountTwoOwner_SignInProtocolRoutesReturnNoLeafLabData(t *testing.T) {
	ctx := context.Background()
	env := newAccountTwoOwnerEnv(t)
	const aSecretName = "a-secret-credential-name"
	_, _, err := env.store.MintNamed(ctx, accountOwnerA, aSecretName)
	require.NoError(t, err)

	provider, err := auth.NewProvider(auth.ProviderConfig{
		Issuer:       "https://leaflab.example.test",
		Resource:     "https://leaflab.example.test/mcp",
		ResourceName: "LeafLab MCP",
		SignInURL:    "/auth/login",
		Resolver: auth.CallerResolverFunc(func(*http.Request) (string, bool) {
			return "", false
		}),
		Credentials: env.store,
	})
	require.NoError(t, err)
	env.app.mcpProvider = provider
	env.app.grantConsent = &grantflow.Consent{CallbackPath: "/agents/consent/callback"}
	mux := http.NewServeMux()
	env.app.setupRoutes(mux)
	env.mux = mux

	const form = "application/x-www-form-urlencoded"
	cases := []struct {
		name, method, target, body, contentType string
	}{
		{"authorize GET", http.MethodGet, "/authorize?response_type=code&client_id=x&redirect_uri=https://client.example.test/cb&state=s", "", ""},
		{"authorize POST", http.MethodPost, "/authorize", "", form},
		{"token POST", http.MethodPost, "/token", "grant_type=authorization_code&code=unknown", form},
		{"register POST", http.MethodPost, "/register", `{"redirect_uris":["https://client.example.test/cb"]}`, "application/json"},
		{"authorization server metadata", http.MethodGet, "/.well-known/oauth-authorization-server", "", ""},
		{"protected resource metadata", http.MethodGet, "/.well-known/oauth-protected-resource", "", ""},
		{"consent callback", http.MethodGet, "/agents/consent/callback?code=unknown&state=unknown", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			env.mux.ServeHTTP(rec, req)
			assert.NotEqual(t, http.StatusInternalServerError, rec.Code)
			body := rec.Body.String()
			assert.NotContains(t, body, accountOwnerA)
			assert.NotContains(t, body, aSecretName)
		})
	}
}
