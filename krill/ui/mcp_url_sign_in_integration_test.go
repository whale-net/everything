//go:build integration

// End-to-end URL-bound sign-in over real Postgres: the real krill/ui provider
// and credentials page, krill/mcp's filtered endpoint and original mounts, and
// the API's auth door. Each service listens on its own address, and the
// client talks to them over real HTTP. Runs as
// //krill/ui:mcp_url_sign_in_integration_test (needs Docker).
package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/api/authdoor"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcp/tools"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/migrate/schema"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/dbtest"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/mcpobs"
	"github.com/whale-net/everything/libs/go/migrate"
)

const (
	ubRedirectURI     = "https://client.test/callback"
	ubProtocolVersion = "2025-06-18"
	ubAPIDevToken     = "ub-api-dev-token"
	ubInitBody        = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"ub-test","version":"0"}}}`
	ubListBody        = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
)

var ubConsentToken = regexp.MustCompile(`name="consent_token" value="([^"]+)"`)

// ubWorld is krill-ui, krill-mcp and the API, each on its own listener, all on
// one database. Each service's public base is the address the others see.
type ubWorld struct {
	pool   *pgxpool.Pool
	app    *App
	ui     string
	mcp    string
	api    string
	client *http.Client
}

func ubDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	db := dbtest.NewPostgres(t.Context(), t, dbtest.Options{})
	sqlDB, err := sql.Open("pgx", db.ConnString)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, migrate.NewRunner(sqlDB, schema.Migrations, schema.Dir).Up())
	return db.Pool
}

// startURLBoundWorld wires the three services as their binaries do.
func startURLBoundWorld(t *testing.T, pool *pgxpool.Pool) ubWorld {
	t.Helper()
	ctx := t.Context()
	uiSrv, mcpSrv, apiSrv := httptest.NewUnstartedServer(nil), httptest.NewUnstartedServer(nil), httptest.NewUnstartedServer(nil)
	w := ubWorld{
		pool: pool,
		ui:   "http://" + uiSrv.Listener.Addr().String(),
		mcp:  "http://" + mcpSrv.Listener.Addr().String(),
		api:  "http://" + apiSrv.Listener.Addr().String(),
		client: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}

	authn, err := htmxauth.NewAuthenticator(ctx, htmxauth.Config{
		Mode: htmxauth.AuthModeNone, SessionSecret: "test-secret", SessionName: "krill_ui_session",
	})
	require.NoError(t, err)
	app := &App{auth: authn, devAuth: true}
	provider, credentials, err := setupMCPAuth(ctx, pool, config{UIPublicURL: w.ui, MCPPublicURL: w.mcp}, app.mcpCallerResolver())
	require.NoError(t, err)
	app.credentials = credentials
	app.boundCredentials = newBoundCredentials(ctx, pool)
	app.signIns = newSignIns(ctx, pool)
	w.app = app

	uiMux := http.NewServeMux()
	provider.Mount(uiMux)
	require.NoError(t, provider.MountSelfServe(uiMux))
	app.mountShellPages(uiMux)
	uiSrv.Config.Handler = uiMux

	mcpSrv.Config.Handler = ubMCPHandler(t, pool, w.mcp, w.ui)
	apiSrv.Config.Handler = authdoor.Middleware(authdoor.Config{
		Roles:    server.RoleConfig{OperatorRole: "op", ReaderRole: "ro"},
		DevToken: ubAPIDevToken,
	})(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusOK) }))

	for _, s := range []*httptest.Server{uiSrv, mcpSrv, apiSrv} {
		s.Start()
		t.Cleanup(s.Close)
	}
	return w
}

// ubMCPHandler is krill/mcp's main.go wiring (newMounts, the plain and bound
// stores, server.NewHTTPHandler and WithEndpoint). main is package main, so
// the same calls are made from the libraries here.
func ubMCPHandler(t *testing.T, pool *pgxpool.Pool, mcpBase, uiBase string) http.Handler {
	t.Helper()
	ctx := t.Context()
	entities := store.New(pool)
	sessions := store.NewSessionStore(pool)
	querier := slice.NewQuerier(entities)
	assembler := work.NewAssembler(entities.Tasks(), querier)

	specSrv, designSrv, workSrv, opsSrv := server.New(), server.New(), server.New(), server.New()
	tools.RegisterAll(server.NewRegistry(specSrv), querier)
	tools.RegisterDesignSurface(server.NewRegistry(designSrv), entities, sessions, assembler, querier)
	tools.RegisterWorkAll(server.NewRegistry(workSrv), entities, sessions, assembler, querier)
	tools.RegisterOpsSurface(server.NewRegistry(opsSrv), entities, sessions, assembler)

	plain, err := auth.NewCredentialStore(ctx, auth.StoreConfig{Pool: pool, PersonaColumn: "persona"})
	require.NoError(t, err)
	resourceMeta := server.ResourceMetadataConfig{Resource: mcpBase, AuthorizationServer: uiBase, ResourceName: "krill MCP"}
	original := server.NewHTTPHandler(specSrv, designSrv, workSrv, opsSrv, plain, resourceMeta)

	bound, err := auth.NewBoundCredentialStore(ctx, auth.BoundStoreConfig{Pool: pool})
	require.NoError(t, err)
	urls, err := mcpurl.New(mcpBase)
	require.NoError(t, err)
	catalog := tools.NewCatalog(entities, sessions, assembler, querier)
	endpoint := server.EndpointConfig{
		Servers:             catalog.Server,
		Credentials:         bound,
		URLs:                urls,
		AuthorizationServer: uiBase,
		ResourceName:        "krill MCP",
	}
	return mcpobs.NewHTTPHandler(server.WithEndpoint(original, endpoint), "krill-mcp")
}

func ubCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(t.Context(), query, args...).Scan(&n))
	return n
}

// noCredentialRows fails unless neither credential table has a row.
func (w ubWorld) noCredentialRows(t *testing.T) {
	t.Helper()
	assert.Zero(t, ubCount(t, w.pool, `SELECT count(*) FROM mcp_credential`), "plain credential rows")
	assert.Zero(t, ubCount(t, w.pool, `SELECT count(*) FROM mcp_bound_credential`), "bound credential rows")
}

func (w ubWorld) do(t *testing.T, req *http.Request) (*http.Response, string) {
	t.Helper()
	resp, err := w.client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(b)
}

func (w ubWorld) get(t *testing.T, target string, header map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	require.NoError(t, err)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return w.do(t, req)
}

func (w ubWorld) postForm(t *testing.T, target string, form url.Values, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(form.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return w.do(t, req)
}

// rpc posts one JSON-RPC message to an MCP URL, with token if it is non-empty.
func (w ubWorld) rpc(t *testing.T, target, token, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", ubProtocolVersion)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return w.do(t, req)
}

// toolNames initializes and lists the tools at target. A refusal returns its
// status and no names.
func (w ubWorld) toolNames(t *testing.T, target, token string) ([]string, int) {
	t.Helper()
	resp, _ := w.rpc(t, target, token, ubInitBody)
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	resp, body := w.rpc(t, target, token, ubListBody)
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode
	}
	var msg struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(ubRPCPayload(t, resp.Header.Get("Content-Type"), body)), &msg), body)
	var names []string
	for _, tool := range msg.Result.Tools {
		names = append(names, tool.Name)
	}
	return names, http.StatusOK
}

// ubRPCPayload returns the JSON-RPC message in a response, from its SSE data
// lines when the server streams it.
func ubRPCPayload(t *testing.T, contentType, body string) string {
	t.Helper()
	if !strings.HasPrefix(contentType, "text/event-stream") {
		return body
	}
	var data []string
	for _, line := range strings.Split(body, "\n") {
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimSpace(rest))
		}
	}
	require.NotEmpty(t, data, body)
	return strings.Join(data, "")
}

func (w ubWorld) register(t *testing.T) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, w.ui+"/register",
		strings.NewReader(`{"client_name":"ub test client","redirect_uris":["`+ubRedirectURI+`"]}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, body := w.do(t, req)
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	var client struct {
		ID string `json:"client_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &client))
	return client.ID
}

// ubVerifier is the PKCE verifier every test client uses.
const ubVerifier = "ub-verifier-ub-verifier-ub-verifier-0123456"

func ubAuthorizeQuery(clientID, resource string) url.Values {
	sum := sha256.Sum256([]byte(ubVerifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {ubRedirectURI},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"state":                 {"ub-state"},
	}
	if resource != "" {
		q["resource"] = []string{resource}
	}
	return q
}

// approve runs GET /authorize for q and the consent form approving it. It
// returns the code and the consent page the user saw.
func (w ubWorld) approve(t *testing.T, q url.Values) (code, consent string) {
	t.Helper()
	resp, body := w.get(t, w.ui+"/authorize?"+q.Encode(), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	m := ubConsentToken.FindStringSubmatch(body)
	require.NotNil(t, m, "consent page carries its token")

	form := url.Values{}
	for k, v := range q {
		form[k] = v
	}
	form.Set("consent_token", m[1])
	form.Set("decision", "approve")
	consent = body
	resp, body = w.postForm(t, w.ui+"/authorize", form, resp.Cookies()...)
	require.Equal(t, http.StatusFound, resp.StatusCode, body)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	code = loc.Query().Get("code")
	require.NotEmpty(t, code, resp.Header.Get("Location"))
	return code, consent
}

// exchange redeems code at /token, naming resource ("" for none) in the request.
func (w ubWorld) exchange(t *testing.T, clientID, code, resource string) (*http.Response, string) {
	t.Helper()
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {ubVerifier},
		"client_id":     {clientID},
		"redirect_uri":  {ubRedirectURI},
	}
	if resource != "" {
		form.Set("resource", resource)
	}
	return w.postForm(t, w.ui+"/token", form)
}

type ubSignedIn struct {
	token   string
	consent string
}

// signIn runs a client's whole sign-in for resource ("" for none) and returns
// the access token and the consent page.
func (w ubWorld) signIn(t *testing.T, resource string) ubSignedIn {
	t.Helper()
	clientID := w.register(t)
	code, consent := w.approve(t, ubAuthorizeQuery(clientID, resource))
	resp, body := w.exchange(t, clientID, code, resource)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &issued))
	return ubSignedIn{token: issued.AccessToken, consent: consent}
}

// authorizeRedirectError returns the error /authorize redirected with.
func authorizeRedirectError(t *testing.T, resp *http.Response) string {
	t.Helper()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(loc.String(), ubRedirectURI), loc.String())
	return loc.Query().Get("error")
}

// Discovery from a client that knows only /mcp: the 401 names metadata for
// the URL as spelled, the sign-in binds to the canonical URL, and that token
// works only there, at the original mounts it was not issued for, and on the API.
func TestURLBoundSignIn_DiscoveryToUseAndTokenBinding(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"

	// The authorization server metadata names the endpoints the client uses.
	resp, body := w.get(t, w.ui+"/.well-known/oauth-authorization-server", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var asMeta map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &asMeta))
	assert.Equal(t, w.ui+"/authorize", asMeta["authorization_endpoint"])
	assert.Equal(t, w.ui+"/token", asMeta["token_endpoint"])
	assert.Equal(t, w.ui+"/register", asMeta["registration_endpoint"])

	var first string
	for i, query := range []string{
		"?personas=work&mode=readonly",
		"?mode=readonly&personas=work",
		"?mode=readonly&personas=%77ork",
	} {
		target := w.mcp + "/mcp" + query
		resp, _ := w.rpc(t, target, "", ubInitBody)
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode, target)
		meta := w.mcp + "/.well-known/oauth-protected-resource/mcp" + query
		require.Contains(t, resp.Header.Get("WWW-Authenticate"), meta, target)

		resp, body = w.get(t, meta, nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, body)
		var prm struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &prm))
		assert.Equal(t, target, prm.Resource)
		assert.Equal(t, []string{w.ui}, prm.AuthorizationServers)

		signed := w.signIn(t, target)
		assert.Contains(t, signed.consent, html.EscapeString(canonical), "consent names the URL")
		names, status := w.toolNames(t, canonical, signed.token)
		require.Equal(t, http.StatusOK, status, target)
		assert.Contains(t, names, "get_task")
		assert.Contains(t, names, "list_products")
		assert.NotContains(t, names, "claim_task", "read-only mode lists no write tool")
		assert.NotContains(t, names, "init_session", "read-only mode lists no tool that creates a record")
		if i == 0 {
			first = signed.token
		}
	}
	assert.Equal(t, 3, ubCount(t, w.pool, `SELECT count(*) FROM mcp_bound_credential WHERE resource = $1`, canonical),
		"each spelling of the URL is one bound sign-in")
	assert.Zero(t, ubCount(t, w.pool, `SELECT count(*) FROM mcp_credential`), "sign-ins to a filtered URL are not plain credentials")

	for _, target := range []string{
		w.mcp + "/mcp",
		w.mcp + "/mcp?personas=spec&mode=readonly",
		w.mcp + "/mcp?personas=work",
		w.mcp + "/mcp/spec",
		w.mcp + "/mcp/design",
		w.mcp + "/mcp/work",
		w.mcp + "/mcp/ops",
	} {
		_, status := w.toolNames(t, target, first)
		assert.Equal(t, http.StatusUnauthorized, status, "bound token at %s", target)
	}

	apiGet := func(token string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, w.api+"/products", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, _ := w.do(t, req)
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusUnauthorized, apiGet(first), "the API refuses an MCP token")
	assert.Equal(t, http.StatusOK, apiGet(ubAPIDevToken), "control: the same door admits its own token")
}

// An exchange naming another URL than the one granted is invalid_target and
// leaves no credential row behind.
func TestURLBoundSignIn_ExchangeAtAnotherURLIsRefused(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	for _, other := range []string{w.mcp + "/mcp", w.mcp + "/mcp/spec", w.mcp + "/mcp?personas=spec"} {
		clientID := w.register(t)
		code, _ := w.approve(t, ubAuthorizeQuery(clientID, w.mcp+"/mcp?personas=work"))
		resp, body := w.exchange(t, clientID, code, other)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, other)
		assert.Contains(t, body, "invalid_target", other)
		assert.NotContains(t, body, "access_token", other)
	}
	w.noCredentialRows(t)
}

// Addresses krill does not serve, and invalid filters, are refused at
// /authorize with invalid_target and no token.
func TestURLBoundSignIn_UnservedAddressesAreInvalidTarget(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	clientID := w.register(t)
	for _, resource := range []string{
		"https://elsewhere.test/mcp?personas=work",
		w.mcp + "/mcp/nope",
		w.mcp + "/mcp?mode=bogus",
		w.mcp + "/mcp?personas=work&personas=spec",
		w.mcp + "/mcp?personas=",
		w.mcp + "/mcp?personas=work&mode=",
	} {
		resp, body := w.get(t, w.ui+"/authorize?"+ubAuthorizeQuery(clientID, resource).Encode(), nil)
		assert.Equal(t, "invalid_target", authorizeRedirectError(t, resp), "%s: %s", resource, body)
	}
	w.noCredentialRows(t)
}

// A sign-in with no resource, or naming the base address or an original
// mount, stays unbound: it works on the mounts and is refused at /mcp.
func TestURLBoundSignIn_UnboundSignInsStillWorkOnOriginalMounts(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	mounts := map[string]string{
		"/mcp/spec":   "get_product_slice",
		"/mcp/design": "get_scope",
		"/mcp/work":   "claim_task",
		"/mcp/ops":    "requeue_task",
	}
	for _, resource := range []string{"", w.mcp, w.mcp + "/mcp/spec", w.mcp + "/mcp/design", w.mcp + "/mcp/work", w.mcp + "/mcp/ops"} {
		signed := w.signIn(t, resource)
		targets := []string{resource}
		if resource == "" || resource == w.mcp {
			targets = []string{w.mcp + "/mcp/spec", w.mcp + "/mcp/design", w.mcp + "/mcp/work", w.mcp + "/mcp/ops"}
		}
		for _, target := range targets {
			names, status := w.toolNames(t, target, signed.token)
			require.Equal(t, http.StatusOK, status, "%q at %s", resource, target)
			want := mounts[target[len(w.mcp):]]
			assert.Contains(t, names, want, target)
		}
		_, status := w.toolNames(t, w.mcp+"/mcp", signed.token)
		assert.Equal(t, http.StatusUnauthorized, status, "unbound token at /mcp for %q", resource)
	}
	assert.Zero(t, ubCount(t, w.pool, `SELECT count(*) FROM mcp_bound_credential`), "no unbound sign-in makes a bound row")
}

// Revoking a sign-in's row on the Credentials page stops its token at once.
func TestURLBoundSignIn_RevokeOnCredentialsPageStopsTokenAtOnce(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	signed := w.signIn(t, w.mcp+"/mcp?personas=work&mode=readonly")
	_, status := w.toolNames(t, canonical, signed.token)
	require.Equal(t, http.StatusOK, status)

	resp, page := w.get(t, w.ui+"/account/credentials", map[string]string{"HX-Request": "true"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, page, html.EscapeString(canonical), "the row shows the URL it works for")
	assert.Contains(t, page, ">Sign-in</td>", "a sign-in row is labelled as one")

	var id string
	require.NoError(t, w.pool.QueryRow(t.Context(),
		`SELECT id::text FROM mcp_bound_credential WHERE resource = $1`, canonical).Scan(&id))
	resp, body := w.postForm(t, w.ui+credentialRevokePath(id), nil)
	require.Less(t, resp.StatusCode, 400, body)

	_, status = w.toolNames(t, canonical, signed.token)
	assert.Equal(t, http.StatusUnauthorized, status, "refused at once after revocation")
	_, page = w.get(t, w.ui+"/account/credentials", map[string]string{"HX-Request": "true"})
	assert.NotContains(t, page, id)
}

// Rollback: a provider without Binding on the same database cannot redeem a
// bound code, and the plain store refuses the bound token it would have made.
func TestURLBoundSignIn_RolledBackProviderCannotRedeemBoundCode(t *testing.T) {
	pool := ubDB(t)
	w := startURLBoundWorld(t, pool)
	ctx := t.Context()
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"

	clientID := w.register(t)
	code, _ := w.approve(t, ubAuthorizeQuery(clientID, w.mcp+"/mcp?personas=work&mode=readonly"))

	recordOrigin, err := hasOriginColumn(ctx, pool)
	require.NoError(t, err)
	oldProvider, _, err := auth.NewPostgresProvider(ctx,
		mcpProviderConfig(pool, config{UIPublicURL: w.ui, MCPPublicURL: w.mcp}, w.app.mcpCallerResolver(), recordOrigin))
	require.NoError(t, err)
	oldMux := http.NewServeMux()
	oldProvider.Mount(oldMux)
	oldSrv := httptest.NewServer(oldMux)
	t.Cleanup(oldSrv.Close)

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {ubVerifier},
		"client_id":     {clientID},
		"redirect_uri":  {ubRedirectURI},
		"resource":      {canonical},
	}
	resp, body := w.postForm(t, oldSrv.URL+"/token", form)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	assert.Contains(t, body, "invalid_grant", "the rolled-back provider cannot see a bound code")
	w.noCredentialRows(t)

	// The code is still redeemable by the current provider.
	resp, body = w.exchange(t, clientID, code, canonical)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &issued))
	_, status := w.toolNames(t, canonical, issued.AccessToken)
	assert.Equal(t, http.StatusOK, status)

	_, _, err = w.app.credentials.Verify(ctx, issued.AccessToken)
	assert.ErrorIs(t, err, auth.ErrInvalidCredential, "the plain store refuses a bound token")
}
