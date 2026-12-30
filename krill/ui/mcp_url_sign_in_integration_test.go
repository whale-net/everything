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
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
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
		`SELECT id::text FROM mcp_sign_in WHERE resource = $1`, canonical).Scan(&id))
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

// ubPair is one client's sign-in tokens: the access token and renewal token
// from the token response, and the client that may renew them.
type ubPair struct {
	clientID  string
	access    string
	renewal   string
	expiresIn int64
}

func ubParsePair(t *testing.T, clientID, body string) ubPair {
	t.Helper()
	var issued struct {
		AccessToken  string `json:"access_token"`
		ExpiresIn    int64  `json:"expires_in"`
		RefreshToken string `json:"refresh_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &issued), body)
	return ubPair{clientID: clientID, access: issued.AccessToken, renewal: issued.RefreshToken, expiresIn: issued.ExpiresIn}
}

// signInPair runs a full sign-in for resource and returns its token pair.
func (w ubWorld) signInPair(t *testing.T, resource string) ubPair {
	t.Helper()
	clientID := w.register(t)
	code, _ := w.approve(t, ubAuthorizeQuery(clientID, resource))
	resp, body := w.exchange(t, clientID, code, resource)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	return ubParsePair(t, clientID, body)
}

// refreshRaw posts grant_type=refresh_token. It uses no testing.T, so it is
// safe from goroutines. resource "" sends none.
func (w ubWorld) refreshRaw(clientID, renewal, resource string) (int, string, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {renewal},
		"client_id":     {clientID},
	}
	if resource != "" {
		form.Set("resource", resource)
	}
	req, err := http.NewRequest(http.MethodPost, w.ui+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := w.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), err
}

// renewPair renews p at resource and returns the new pair; it fails unless the renewal succeeds.
func (w ubWorld) renewPair(t *testing.T, p ubPair, resource string) ubPair {
	t.Helper()
	status, body, err := w.refreshRaw(p.clientID, p.renewal, resource)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, body)
	return ubParsePair(t, p.clientID, body)
}

func (w ubWorld) signInIDFor(t *testing.T, clientID string) string {
	t.Helper()
	var id string
	require.NoError(t, w.pool.QueryRow(t.Context(),
		`SELECT id::text FROM mcp_sign_in WHERE client_id = $1`, clientID).Scan(&id))
	return id
}

// ubAge moves a sign-in's stored timestamps back by d, as if d more time had
// passed. The store reads its clock from the database, so this is the clock.
func (w ubWorld) ubAge(t *testing.T, signInID string, d time.Duration) {
	t.Helper()
	iv := fmt.Sprintf("%d seconds", int64(d/time.Second))
	for _, q := range []string{
		`UPDATE mcp_sign_in SET created_at = created_at - $2::interval,
			last_renewed_at = last_renewed_at - $2::interval, ended_at = ended_at - $2::interval
			WHERE id = $1`,
		`UPDATE mcp_renewal_token SET used_at = used_at - $2::interval, replaced_at = replaced_at - $2::interval
			WHERE sign_in_id = $1`,
		`UPDATE mcp_bound_credential SET created_at = created_at - $2::interval,
			last_used_at = last_used_at - $2::interval, expires_at = expires_at - $2::interval,
			revoked_at = revoked_at - $2::interval
			WHERE sign_in_id = $1`,
	} {
		_, err := w.pool.Exec(t.Context(), q, signInID, iv)
		require.NoError(t, err, q)
	}
}

// credentialCounts returns the rows in the sign-in, renewal and bound tables.
func (w ubWorld) credentialCounts(t *testing.T) [3]int {
	t.Helper()
	return [3]int{
		ubCount(t, w.pool, `SELECT count(*) FROM mcp_sign_in`),
		ubCount(t, w.pool, `SELECT count(*) FROM mcp_renewal_token`),
		ubCount(t, w.pool, `SELECT count(*) FROM mcp_bound_credential`),
	}
}

// apiStatus is the status of GET /products at the API with token as bearer.
func (w ubWorld) apiStatus(t *testing.T, token string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, w.api+"/products", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, _ := w.do(t, req)
	return resp.StatusCode
}

// An hour after sign-in the access token is refused; the client renews without
// a browser, the new token lists the same tools, and the sign-in keeps its URL and identity.
func TestURLBoundSignIn_AccessTokenStopsAtOneHourAndRenews(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	pair := w.signInPair(t, w.mcp+"/mcp?personas=work&mode=readonly")
	assert.Equal(t, int64(3600), pair.expiresIn, "the token response states the one-hour lifetime")
	before, status := w.toolNames(t, canonical, pair.access)
	require.Equal(t, http.StatusOK, status)

	id := w.signInIDFor(t, pair.clientID)
	w.ubAge(t, id, 61*time.Minute)
	_, status = w.toolNames(t, canonical, pair.access)
	assert.Equal(t, http.StatusUnauthorized, status, "the access token is refused an hour after sign-in")

	next := w.renewPair(t, pair, canonical)
	assert.Equal(t, int64(3600), next.expiresIn)
	assert.NotEqual(t, pair.access, next.access)
	after, status := w.toolNames(t, canonical, next.access)
	require.Equal(t, http.StatusOK, status, "the renewed access token works")
	assert.Equal(t, before, after, "the renewed token lists the same tools")

	var total, distinct int
	var resource string
	require.NoError(t, w.pool.QueryRow(t.Context(),
		`SELECT count(*), count(DISTINCT (identity, persona, resource)) FROM mcp_bound_credential WHERE sign_in_id = $1`,
		id).Scan(&total, &distinct))
	assert.Equal(t, 2, total, "each pair issued one access row")
	assert.Equal(t, 1, distinct, "identity, persona and URL are unchanged by renewal")
	require.NoError(t, w.pool.QueryRow(t.Context(),
		`SELECT DISTINCT resource FROM mcp_bound_credential WHERE sign_in_id = $1`, id).Scan(&resource))
	assert.Equal(t, canonical, resource)
}

// Two processes of one client renewing the same token at once both get working tokens.
func TestURLBoundSignIn_SimultaneousRenewalsBothWork(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	pair := w.signInPair(t, canonical)

	const n = 2
	type result struct {
		status int
		body   string
		err    error
	}
	results := make([]result, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i].status, results[i].body, results[i].err = w.refreshRaw(pair.clientID, pair.renewal, canonical)
		}(i)
	}
	close(start)
	wg.Wait()

	var pairs []ubPair
	for _, r := range results {
		require.NoError(t, r.err)
		require.Equal(t, http.StatusOK, r.status, r.body)
		pairs = append(pairs, ubParsePair(t, pair.clientID, r.body))
	}
	for _, p := range pairs {
		_, status := w.toolNames(t, canonical, p.access)
		assert.Equal(t, http.StatusOK, status, "each renewal's access token works")
	}
	id := w.signInIDFor(t, pair.clientID)
	assert.Zero(t, ubCount(t, w.pool, `SELECT count(*) FROM mcp_sign_in WHERE id = $1 AND ended_at IS NOT NULL`, id),
		"the sign-in stays live")
}

// A lost renewal answer: once the replaced token is more than 60 seconds old
// and nothing from its replacement was used, the old token gets a new pair and
// the unused one is refused. Using the new pair and then presenting the old
// token again ends that sign-in only; the user's other sign-in and hand-made
// credential keep working.
func TestURLBoundSignIn_LostAnswerRetryAndLateReuse(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	ctx := t.Context()
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	signed := w.signInPair(t, canonical)
	other := w.signInPair(t, canonical)
	id := w.signInIDFor(t, signed.clientID)

	var identity string
	require.NoError(t, w.pool.QueryRow(ctx, `SELECT identity FROM mcp_sign_in WHERE id = $1`, id).Scan(&identity))
	var persona string
	require.NoError(t, w.pool.QueryRow(ctx, `SELECT persona FROM mcp_sign_in WHERE id = $1`, id).Scan(&persona))
	handToken, _, err := newBoundCredentials(ctx, w.pool).MintHandMade(auth.WithPersona(ctx, persona), identity, canonical,
		"hand made", auth.OriginSelfServe, time.Now().Add(30*24*time.Hour))
	require.NoError(t, err)

	// The answer to this renewal is lost: the client never uses the pair it carries.
	lost := w.renewPair(t, signed, canonical)

	w.ubAge(t, id, 61*time.Second)
	retry := w.renewPair(t, signed, canonical)
	_, status := w.toolNames(t, canonical, retry.access)
	require.Equal(t, http.StatusOK, status, "the retried renewal's access token works")
	_, status = w.toolNames(t, canonical, lost.access)
	assert.Equal(t, http.StatusUnauthorized, status, "the unused access token from the lost answer is refused")

	// Late reuse of the old token, after its replacement was used.
	status, body, err := w.refreshRaw(signed.clientID, signed.renewal, canonical)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_grant")
	assert.NotContains(t, body, "access_token")

	_, status = w.toolNames(t, canonical, retry.access)
	assert.Equal(t, http.StatusUnauthorized, status, "the sign-in ended: its access token is refused")
	status, body, err = w.refreshRaw(signed.clientID, retry.renewal, canonical)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_grant", "the sign-in's renewal token is refused")
	assert.NotZero(t, ubCount(t, w.pool, `SELECT count(*) FROM mcp_sign_in WHERE id = $1 AND end_reason = 'reused'`, id))

	_, status = w.toolNames(t, canonical, other.access)
	assert.Equal(t, http.StatusOK, status, "the user's other sign-in still works")
	_, status = w.toolNames(t, canonical, handToken)
	assert.Equal(t, http.StatusOK, status, "the user's hand-made credential still works")
}

// Revoking on the Credentials page refuses both the access token and the renewal
// token at once, though the access token's hour has not passed.
func TestURLBoundSignIn_RevokeRefusesAccessAndRenewalAtOnce(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	pair := w.signInPair(t, canonical)
	_, status := w.toolNames(t, canonical, pair.access)
	require.Equal(t, http.StatusOK, status)

	id := w.signInIDFor(t, pair.clientID)
	resp, body := w.postForm(t, w.ui+credentialRevokePath(id), nil)
	require.Less(t, resp.StatusCode, 400, body)

	_, status = w.toolNames(t, canonical, pair.access)
	assert.Equal(t, http.StatusUnauthorized, status, "the access token is refused at once")
	status, body, err := w.refreshRaw(pair.clientID, pair.renewal, canonical)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_grant", "the renewal token is refused at once")
	assert.NotContains(t, body, "access_token")
}

// A renewal token is refused as a bearer token at every MCP address and the API.
func TestURLBoundSignIn_RenewalTokenIsNotABearerToken(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	pair := w.signInPair(t, canonical)

	for _, target := range []string{
		canonical,
		w.mcp + "/mcp",
		w.mcp + "/mcp/spec",
		w.mcp + "/mcp/design",
		w.mcp + "/mcp/work",
		w.mcp + "/mcp/ops",
	} {
		_, status := w.toolNames(t, target, pair.renewal)
		assert.Equal(t, http.StatusUnauthorized, status, "renewal token at %s", target)
	}
	assert.Equal(t, http.StatusUnauthorized, w.apiStatus(t, pair.renewal), "renewal token at the API")
}

// A renewal naming another URL, or presented by another client, issues nothing
// and leaves the renewal token working for its own client. A sign-in unused for
// 30 days lapses and its renewal is refused.
func TestURLBoundSignIn_RenewalRefusalsIssueNothing(t *testing.T) {
	w := startURLBoundWorld(t, ubDB(t))
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	pair := w.signInPair(t, canonical)
	stranger := w.register(t)
	before := w.credentialCounts(t)

	status, body, err := w.refreshRaw(pair.clientID, pair.renewal, w.mcp+"/mcp?personas=spec&mode=readonly")
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_target")
	assert.NotContains(t, body, "access_token")

	status, body, err = w.refreshRaw(pair.clientID, pair.renewal, w.mcp+"/mcp/spec")
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_target")

	status, body, err = w.refreshRaw(stranger, pair.renewal, canonical)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_grant", "another client cannot renew")
	assert.NotContains(t, body, "access_token")
	assert.Equal(t, before, w.credentialCounts(t), "refusals change no row")

	next := w.renewPair(t, pair, canonical)
	id := w.signInIDFor(t, pair.clientID)
	w.ubAge(t, id, 30*24*time.Hour+time.Minute)
	status, body, err = w.refreshRaw(pair.clientID, next.renewal, canonical)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "invalid_grant", "a sign-in unused for 30 days lapses")
	assert.NotContains(t, body, "access_token")
	assert.Equal(t, before[2]+1, w.credentialCounts(t)[2], "only the renewal before the lapse added a row")
}

// While mcp_sign_in is missing, a bound sign-in and a renewal fail, issue no
// token and write no credential row.
func TestURLBoundSignIn_MissingSignInTableIssuesNoToken(t *testing.T) {
	pool := ubDB(t)
	w := startURLBoundWorld(t, pool)
	ctx := t.Context()
	canonical := w.mcp + "/mcp?mode=readonly&personas=work"
	signed := w.signInPair(t, canonical)
	before := w.credentialCounts(t)

	_, err := pool.Exec(ctx, `ALTER TABLE mcp_sign_in RENAME TO mcp_sign_in_hidden`)
	require.NoError(t, err)

	clientID := w.register(t)
	code, _ := w.approve(t, ubAuthorizeQuery(clientID, canonical))
	resp, body := w.exchange(t, clientID, code, canonical)
	assert.NotEqual(t, http.StatusOK, resp.StatusCode, body)
	assert.NotContains(t, body, "access_token", "no sign-in is issued while the table is missing")

	status, body, err := w.refreshRaw(signed.clientID, signed.renewal, canonical)
	require.NoError(t, err)
	assert.NotEqual(t, http.StatusOK, status, body)
	assert.NotContains(t, body, "access_token")
	assert.NotContains(t, body, "refresh_token")

	assert.Equal(t, [2]int{before[1], before[2]}, [2]int{
		ubCount(t, pool, `SELECT count(*) FROM mcp_renewal_token`),
		ubCount(t, pool, `SELECT count(*) FROM mcp_bound_credential`),
	}, "no row is written while the table is missing")
}
